// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"github.com/bodaay/HuggingFaceModelDownloader/pkg/hfdownloader"
)

// LiveRenderer renders a cross-platform, adaptive, colorful progress table.
// - Uses ANSI when available; plain text fallback otherwise.
// - Adapts to terminal width/height.
// - Shows job header + totals + active file rows with progress bars.
type LiveRenderer struct {
	job hfdownloader.Job
	cfg hfdownloader.Settings

	mu        sync.Mutex
	start     time.Time
	events    chan hfdownloader.ProgressEvent
	done      chan struct{}
	loopDone  chan struct{}
	stopped   bool
	hideCur   bool
	altScreen bool // using the alternate screen buffer (full-window view)
	supports  bool // ANSI + interactive
	noColor   bool

	restoreConsole func() // restores the Windows console mode, if changed

	// previous frame, used to repaint only changed rows
	lastLines []string
	lastWidth int

	// frame counter driving indeterminate progress animations
	animFrame int

	// final results shown after leaving the alternate screen
	doneMsg  string
	warnings []string

	// phases already logged in plain (non-interactive) mode
	plainSeen map[string]struct{}

	// aggregate
	totalFiles int
	totalBytes int64

	// per-file state
	files map[string]*fileState

	// overall sliding-window transfer speed
	overallSamples []speedPoint
	overallSpeed   float64
}

type fileState struct {
	path   string
	total  int64
	bytes  int64
	status string // "queued","checking","downloading","done","skip","error"
	err    string

	// stage is a sub-state of "downloading" once bytes stop flowing:
	// "merge" (assembling parts), "merge+verify" (hashing them in the same
	// pass), "verify" (hashing) or "retry".
	stage      string
	stageBytes int64

	// sliding-window speed samples/rates for downloads and stage work
	// (checking, assembling/merging, verifying)
	dlSamples    []speedPoint
	dlSpeed      float64
	stageSamples []speedPoint
	stageSpeed   float64

	// metrics
	started  time.Time // when the file entered active processing (check/download)
	finished time.Time // when the file completed, was skipped, or failed
}

// speedWindow is how far back the speed averages look. A multi-second window
// smooths out the bursty arrivals of parallel HTTP requests, giving a stable
// and more representative transfer rate than a per-tick delta.
const speedWindow = 3 * time.Second

type speedPoint struct {
	t     time.Time
	bytes int64
}

// recordSpeed appends a byte-count sample and returns the average rate over
// the last window, along with the trimmed sample history.
func recordSpeed(samples []speedPoint, now time.Time, bytes int64, window time.Duration) ([]speedPoint, float64) {
	samples = append(samples, speedPoint{t: now, bytes: bytes})
	cutoff := now.Add(-window)
	drop := 0
	for drop+1 < len(samples) && samples[drop+1].t.Before(cutoff) {
		drop++
	}
	if drop > 0 {
		copy(samples, samples[drop:])
		samples = samples[:len(samples)-drop]
	}
	if len(samples) < 2 {
		return samples, 0
	}
	first := samples[0]
	last := samples[len(samples)-1]
	dt := last.t.Sub(first.t).Seconds()
	if dt < 0.25 {
		return samples, 0
	}
	delta := last.bytes - first.bytes
	if delta <= 0 {
		return samples, 0
	}
	return samples, float64(delta) / dt
}

// NewLiveRenderer creates a new live TUI renderer.
func NewLiveRenderer(job hfdownloader.Job, cfg hfdownloader.Settings) *LiveRenderer {
	lr := &LiveRenderer{
		job:      job,
		cfg:      cfg,
		start:    time.Now(),
		events:   make(chan hfdownloader.ProgressEvent, 2048),
		done:     make(chan struct{}),
		loopDone: make(chan struct{}),
		files:    map[string]*fileState{},
		noColor:  os.Getenv("NO_COLOR") != "",
	}
	// Detect interactive + ANSI support. On Windows this also switches the
	// console into VT mode so the escape sequences issued below are
	// interpreted instead of being echoed as literal text.
	if isInteractive() && ansiOkay() {
		if restore, ok := enableVirtualTerminal(); ok {
			lr.supports = true
			lr.restoreConsole = restore
		}
	}
	if lr.supports {
		// Take over the whole terminal with the alternate screen buffer so the
		// progress table updates in place, stays put at the top of the window,
		// and leaves the user's scrollback untouched on exit.
		lr.altScreen = true
		lr.hideCur = true
		fmt.Fprint(os.Stdout, "\x1b[?1049h\x1b[?25l\x1b[2J\x1b[H")
	}
	go lr.loop()
	return lr
}

// Close stops the renderer and restores the terminal.
func (lr *LiveRenderer) Close() {
	lr.mu.Lock()
	if lr.stopped {
		lr.mu.Unlock()
		return
	}
	lr.stopped = true
	close(lr.done)
	lr.mu.Unlock()

	// Wait for the render loop to exit so no frame races with the restore.
	<-lr.loopDone

	if lr.altScreen {
		// Leave the alternate screen and show the cursor again; the normal
		// screen content (scrollback) is untouched.
		fmt.Fprint(os.Stdout, "\x1b[?25h\x1b[?1049l")
		lr.printFinalSummary()
	} else if lr.hideCur {
		fmt.Fprint(os.Stdout, "\x1b[?25h")
	}
	if lr.restoreConsole != nil {
		lr.restoreConsole()
	}
}

// Handler returns a ProgressFunc that feeds events to the renderer.
func (lr *LiveRenderer) Handler() hfdownloader.ProgressFunc {
	return func(ev hfdownloader.ProgressEvent) {
		switch ev.Event {
		case "file_progress", "file_assemble", "file_verify":
			// High-frequency, superseded by the next update: drop if the UI
			// is congested so rendering stays smooth.
			select {
			case lr.events <- ev:
			default:
			}
		default:
			// State transitions (file_done, error, ...) must never be
			// dropped or a finished file would look stuck forever.
			select {
			case lr.events <- ev:
			case <-lr.done:
			}
		}
	}
}

func (lr *LiveRenderer) loop() {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-lr.done:
			lr.drainEvents()
			close(lr.loopDone)
			return
		case ev := <-lr.events:
			lr.apply(ev)
		case <-ticker.C:
			if lr.supports {
				lr.render()
			}
		}
	}
}

// drainEvents applies every event still queued so the final summary reflects
// the last progress updates emitted before the downloader returned.
func (lr *LiveRenderer) drainEvents() {
	for {
		select {
		case ev := <-lr.events:
			lr.apply(ev)
		default:
			return
		}
	}
}

func (lr *LiveRenderer) apply(ev hfdownloader.ProgressEvent) {
	lr.mu.Lock()
	defer lr.mu.Unlock()

	if !lr.supports {
		lr.logPlain(ev)
	}

	switch ev.Event {
	case "plan_item":
		fs := lr.ensure(ev.Path)
		fs.total = ev.Total
		fs.status = "queued"
		lr.totalFiles++
		lr.totalBytes += ev.Total
	case "file_check":
		// Local skip check in progress; the file is either skipped or moves
		// on to file_start once the check returns. Downloaded carries bytes
		// hashed so far when the check is computing a local file hash.
		fs := lr.ensure(ev.Path)
		if fs.status != "checking" {
			fs.stageSamples = nil
			fs.stageSpeed = 0
		}
		if ev.Total > 0 {
			fs.total = ev.Total
		}
		if ev.Downloaded > 0 {
			fs.stageBytes = ev.Downloaded
		}
		fs.status = "checking"
		if fs.started.IsZero() {
			fs.started = time.Now()
		}
	case "file_start":
		fs := lr.ensure(ev.Path)
		fs.total = ev.Total
		fs.status = "downloading"
		fs.stage = ""
		fs.stageBytes = 0
		fs.stageSamples = nil
		fs.stageSpeed = 0
		fs.dlSamples = nil
		fs.dlSpeed = 0
		if fs.started.IsZero() {
			fs.started = time.Now()
		}
	case "file_progress":
		fs := lr.ensure(ev.Path)
		prevBytes := fs.bytes
		// Only update total if it's provided and reasonable
		if ev.Total > 0 {
			fs.total = ev.Total
		}
		// Prefer Downloaded (cumulative) over Bytes (legacy/delta)
		if ev.Downloaded > 0 {
			fs.bytes = ev.Downloaded
		} else if ev.Bytes > 0 {
			fs.bytes = ev.Bytes
		}
		// Clear a retry marker only once bytes move again: the multipart
		// ticker keeps reporting unchanged totals while a part retries.
		if fs.stage == "retry" && fs.bytes > prevBytes {
			fs.stage = ""
		}
	case "file_assemble", "file_verify":
		fs := lr.ensure(ev.Path)
		newStage := "merge"
		if ev.Event == "file_verify" {
			newStage = "verify"
		} else if ev.Message == "verifying" {
			newStage = "merge+verify"
		}
		if fs.stage != newStage {
			// New stage phase: measure its throughput from a clean sample set.
			fs.stageSamples = nil
			fs.stageSpeed = 0
		}
		fs.stage = newStage
		fs.stageBytes = ev.Downloaded
	case "file_done":
		fs := lr.ensure(ev.Path)
		fs.stage = ""
		if strings.HasPrefix(strings.ToLower(ev.Message), "skip") {
			fs.status = "skip"
		} else {
			fs.status = "done"
		}
		fs.bytes = fs.total
		fs.finished = time.Now()
		// Skipped files never get a file_start event (and older callers may
		// not emit file_check), so give them a start timestamp too; otherwise
		// every skipped file shares the zero time and would sort in arbitrary
		// map order from frame to frame.
		if fs.started.IsZero() {
			fs.started = fs.finished
		}
		fs.dlSamples = nil
		fs.dlSpeed = 0
		fs.stageSamples = nil
		fs.stageSpeed = 0
	case "retry":
		fs := lr.ensure(ev.Path)
		fs.stage = "retry"
	case "error":
		if ev.Path == "" {
			// Process-level error without a file context: keep it out of the
			// file table so it doesn't create a blank row; the CLI prints the
			// returned error after the renderer closes.
			break
		}
		fs := lr.ensure(ev.Path)
		fs.status = "error"
		fs.err = ev.Message
		fs.finished = time.Now()
		fs.dlSamples = nil
		fs.dlSpeed = 0
		fs.stageSamples = nil
		fs.stageSpeed = 0
	case "warning":
		lr.warnings = append(lr.warnings, ev.Message)
	case "done":
		lr.doneMsg = ev.Message
	}
}

// logPlain emits line-oriented progress for non-interactive output (pipes,
// redirected files, terminals without ANSI support). Only state transitions
// are printed, so the output never scrolls like a periodic full redraw would.
func (lr *LiveRenderer) logPlain(ev hfdownloader.ProgressEvent) {
	switch ev.Event {
	case "scan_start":
		rev := lr.job.Revision
		if rev == "" {
			rev = "main"
		}
		fmt.Printf("Scanning %s@%s ...\n", lr.job.Repo, rev)
	case "file_start":
		fmt.Printf("downloading: %s (%d bytes)\n", ev.Path, ev.Total)
	case "file_assemble", "file_verify":
		// Both are emitted repeatedly while parts are processed; announce
		// each phase once per file.
		if lr.plainSeen == nil {
			lr.plainSeen = map[string]struct{}{}
		}
		key := ev.Event + "\x00" + ev.Path
		if _, seen := lr.plainSeen[key]; !seen {
			lr.plainSeen[key] = struct{}{}
			verb := "assembling"
			if ev.Event == "file_verify" {
				verb = "verifying"
			} else if ev.Message == "verifying" {
				verb = "assembling and verifying"
			}
			fmt.Printf("%s: %s\n", verb, ev.Path)
		}
	case "file_done":
		if strings.HasPrefix(strings.ToLower(ev.Message), "skip") {
			fmt.Printf("skip: %s %s\n", ev.Path, ev.Message)
		} else {
			fmt.Printf("done: %s\n", ev.Path)
		}
	case "retry":
		fmt.Printf("retry %s (attempt %d): %s\n", ev.Path, ev.Attempt, ev.Message)
	case "error":
		if ev.Path != "" && !strings.Contains(ev.Message, ev.Path) {
			fmt.Fprintf(os.Stderr, "error: %s: %s\n", ev.Path, ev.Message)
		} else {
			fmt.Fprintf(os.Stderr, "error: %s\n", ev.Message)
		}
	case "warning":
		fmt.Fprintf(os.Stderr, "warning: %s\n", ev.Message)
	case "done":
		if ev.Message != "" {
			fmt.Println(ev.Message)
		}
	}
}

func (lr *LiveRenderer) ensure(path string) *fileState {
	if fs, ok := lr.files[path]; ok {
		return fs
	}
	fs := &fileState{path: path}
	lr.files[path] = fs
	return fs
}

func (lr *LiveRenderer) render() {
	lr.mu.Lock()
	defer lr.mu.Unlock()

	// Advance the animation clock used by indeterminate progress bars.
	lr.animFrame++

	// compute size
	w, h := termSize()
	if w < 2 {
		w = 2
	}
	if h < 8 {
		h = 8
	}
	// Keep the last column unused so a full-width row never triggers an
	// automatic line wrap, which would break the cursor-addressed layout.
	lw := w - 1

	// aggregate totals - compute from individual file states (more accurate)
	var aggBytes int64
	var aggTotal int64
	var speedBytes int64
	var active []*fileState
	var doneCnt, skipCnt, errCnt int
	for _, fs := range lr.files {
		if fs.status == "downloading" || fs.status == "checking" {
			active = append(active, fs)
		}
		if fs.status == "done" {
			doneCnt++
		}
		if fs.status == "skip" {
			skipCnt++
		}
		if fs.status == "error" {
			errCnt++
		}
		// Accumulate total from each file's known total (more accurate than plan_item accumulation)
		aggTotal += fs.total
		if fs.bytes > 0 {
			aggBytes += fs.bytes
		} else if fs.status == "done" || fs.status == "skip" {
			aggBytes += fs.total
		}
		// Skipped files jump from 0 to their full size when they complete;
		// exclude that from the speed sample so it doesn't show up as a fake
		// burst of transfer speed.
		if fs.status != "skip" {
			speedBytes += fs.bytes
		}
	}
	// Use computed total if we have files, otherwise fall back to plan_item total
	if aggTotal > 0 {
		lr.totalBytes = aggTotal
	}
	queued := lr.totalFiles - (len(active) + doneCnt + skipCnt + errCnt)
	if queued < 0 {
		queued = 0
	}

	// overall speed: sliding-window average over the last few seconds
	lr.overallSamples, lr.overallSpeed = recordSpeed(lr.overallSamples, time.Now(), speedBytes, speedWindow)
	speed := lr.overallSpeed

	// overall ETA
	var etaStr string
	if speed > 0 && lr.totalBytes > 0 && aggBytes < lr.totalBytes {
		rem := float64(lr.totalBytes-aggBytes) / speed
		etaStr = fmtDuration(time.Duration(rem) * time.Second)
	} else {
		etaStr = "—"
	}

	// Compose the frame in memory, then flush only changed rows.
	lines := make([]string, 0, h)

	// Header
	rev := lr.job.Revision
	if rev == "" {
		rev = "main"
	}
	jobline := fmt.Sprintf("Repo: %s   Rev: %s   Dataset: %v", lr.job.Repo, rev, lr.job.IsDataset)
	lines = append(lines, colorize(lr.bold(jobline), "fg=cyan", lr))
	cfgline := fmt.Sprintf("Out: %s   Conns: %d   MaxActive: %d   Verify: %s   Retries: %d   Threshold: %s",
		lr.cfg.OutputDir, lr.cfg.Concurrency, lr.cfg.MaxActiveDownloads, lr.cfg.Verify, lr.cfg.Retries, lr.cfg.MultipartThreshold)
	lines = append(lines, lr.dim(cfgline))

	// Totals line with bar
	prog := float64(0)
	if lr.totalBytes > 0 {
		prog = float64(aggBytes) / float64(lr.totalBytes)
		if prog < 0 {
			prog = 0
		}
		if prog > 1 {
			prog = 1
		}
	}
	bar := renderBar(int(float64(lw)*0.4), prog, lr) // 40% of width
	speedStr := humanBytes(int64(speed)) + "/s"
	lines = append(lines, fmt.Sprintf("%s  %s  %s/%s  %s  ETA %s",
		colorize(bar, "fg=green", lr),
		percent(prog),
		humanBytes(aggBytes), humanBytes(lr.totalBytes),
		speedStr, etaStr,
	))

	// Table header
	lines = append(lines, "")
	lay := computeRowLayout(lw)
	lines = append(lines, lr.headerRow(lay))

	// Determine rows to show. Six lines are fixed (repo, config, totals,
	// blank, table header, footer); keep one spare row at the bottom.
	maxRows := h - 7
	if maxRows < 1 {
		maxRows = 1
	}

	// Keep active rows in download start order so they never swap positions
	// when one file's progress overtakes another. The path tie-break keeps
	// the order deterministic if two files start at the same instant.
	sort.Slice(active, func(i, j int) bool {
		if !active[i].started.Equal(active[j].started) {
			return active[i].started.Before(active[j].started)
		}
		return active[i].path < active[j].path
	})

	// Compose rows
	shown := 0
	for _, fs := range active {
		if shown >= maxRows {
			break
		}
		shown++
		lines = append(lines, renderFileRow(fs, lay, lr))
	}

	// If space remains, show recently finished or queued small set
	if shown < maxRows {
		var rest []*fileState
		for _, fs := range lr.files {
			if fs.status == "done" || fs.status == "skip" || fs.status == "error" {
				rest = append(rest, fs)
			}
		}
		// Most recently finished first; the path tie-break keeps the order
		// stable when timestamps are equal (e.g. legacy entries).
		sort.Slice(rest, func(i, j int) bool {
			ti, tj := rest[i].finished, rest[j].finished
			if ti.IsZero() {
				ti = rest[i].started
			}
			if tj.IsZero() {
				tj = rest[j].started
			}
			if !ti.Equal(tj) {
				return ti.After(tj)
			}
			return rest[i].path < rest[j].path
		})
		for _, fs := range rest {
			if shown >= maxRows {
				break
			}
			lines = append(lines, renderFileRow(fs, lay, lr))
			shown++
		}
	}

	// Footer hint
	lines = append(lines, lr.dim(fmt.Sprintf("Press Ctrl+C to cancel • %s %s",
		runtime.GOOS, runtime.GOARCH)))

	// Keep every row within the terminal width so nothing wraps and shifts
	// the cursor-addressed layout.
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, lw, "")
	}
	lr.flush(lines, lw)
}

// flush writes only the rows that changed since the previous frame using
// absolute cursor addressing and erase-to-end-of-line. The screen is never
// cleared between frames, which is what keeps the live view flicker-free.
func (lr *LiveRenderer) flush(lines []string, w int) {
	var b strings.Builder
	prev := lr.lastLines
	full := prev == nil || lr.lastWidth != w
	for i, line := range lines {
		if !full && i < len(prev) && prev[i] == line {
			continue
		}
		fmt.Fprintf(&b, "\x1b[%d;1H%s\x1b[K", i+1, line)
	}
	// Erase rows that were part of the previous frame but are gone now.
	for i := len(lines); i < len(prev); i++ {
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[K", i+1)
	}
	if b.Len() > 0 {
		_, _ = os.Stdout.WriteString(b.String())
	}
	lr.lastLines = append(lr.lastLines[:0], lines...)
	lr.lastWidth = w
}

// printFinalSummary writes the download outcome on the normal screen after the
// alternate-screen progress view has been torn down.
func (lr *LiveRenderer) printFinalSummary() {
	lr.mu.Lock()
	msg := lr.doneMsg
	warnings := append([]string(nil), lr.warnings...)
	var aggBytes, aggTotal int64
	var doneCnt, skipCnt, errCnt int
	for _, fs := range lr.files {
		aggTotal += fs.total
		if fs.bytes > 0 {
			aggBytes += fs.bytes
		} else if fs.status == "done" || fs.status == "skip" {
			aggBytes += fs.total
		}
		switch fs.status {
		case "done":
			doneCnt++
		case "skip":
			skipCnt++
		case "error":
			errCnt++
		}
	}
	lr.mu.Unlock()

	for _, w := range warnings {
		fmt.Fprintf(os.Stderr, "warning: %s\n", w)
	}
	if msg != "" {
		fmt.Println(msg)
		return
	}
	// Interrupted or failed before the downloader reported completion.
	prog := float64(0)
	if aggTotal > 0 {
		prog = float64(aggBytes) / float64(aggTotal)
	}
	fmt.Printf("stopped: %s/%s (%s), %d done, %d skipped, %d failed\n",
		humanBytes(aggBytes), humanBytes(aggTotal), percent(prog), doneCnt, skipCnt, errCnt)
}

type rowLayout struct {
	statusW   int
	fileW     int
	progressW int
	speedW    int
	etaW      int
}

// computeRowLayout derives fixed column widths so the header and every file
// row line up and fit within w columns (including the four 2-space gutters).
func computeRowLayout(w int) rowLayout {
	const (
		statusW = 13 // widest status: "▶ downloading"
		speedW  = 13 // widest speed: "1023.99 KiB/s"
		etaW    = 9
	)
	remain := w - (statusW + speedW + etaW + 8)
	if remain < 20 {
		remain = 20
	}
	fileW := remain / 2
	if fileW < 18 {
		fileW = 18
	}
	return rowLayout{
		statusW:   statusW,
		fileW:     fileW,
		progressW: remain - fileW,
		speedW:    speedW,
		etaW:      etaW,
	}
}

func renderFileRow(fs *fileState, lay rowLayout, lr *LiveRenderer) string {
	// status
	var st, col string
	switch fs.status {
	case "downloading":
		st, col = "▶", "fg=yellow"
	case "checking":
		st, col = "…", "fg=cyan"
	case "done":
		st, col = "✓", "fg=green"
	case "skip":
		st, col = "•", "fg=blue"
	case "error":
		st, col = "×", "fg=red"
	default:
		st, col = "…", "fg=magenta"
	}
	label := fs.status
	if fs.status == "downloading" && fs.stage != "" {
		label = fs.stage
		st, col = "⟳", "fg=cyan"
		if fs.stage == "retry" {
			st, col = "↻", "fg=yellow"
		}
	}
	status := fit(colorize(st+" "+label, col, lr), lay.statusW)

	// filename
	name := ellipsizeMiddle(fs.path, lay.fileW)

	// Progress column: fixed-width bar + padded text. The widest progress
	// text is " 1023.99 KiB/1023.99 KiB 100%" (29 columns).
	textW := 29
	if textW > lay.progressW-3 {
		textW = lay.progressW - 3
	}
	if textW < 0 {
		textW = 0
	}
	barW := lay.progressW - textW
	if barW < 3 {
		barW = 3
	}

	// progress
	var p float64
	if fs.total > 0 {
		p = float64(fs.bytes) / float64(fs.total)
		if p < 0 {
			p = 0
		}
		if p > 1 {
			p = 1
		}
	}
	checking := fs.status == "checking"
	checkingProgress := checking && fs.stageBytes > 0 && fs.total > 0
	stagePhase := fs.status == "downloading" && (fs.stage == "merge" || fs.stage == "merge+verify" || fs.stage == "verify")
	var bar, progTxt string
	switch {
	case checkingProgress:
		// Local file hashing during the skip check: show real check progress.
		p = float64(fs.stageBytes) / float64(fs.total)
		if p > 1 {
			p = 1
		}
		bar = renderBar(barW, p, lr)
		progTxt = fmt.Sprintf(" checking %s", percent(p))
	case checking:
		// No byte-level progress (e.g. quick metadata lookup): animate an
		// indeterminate bar so the row visibly shows activity.
		bar = renderIndeterminateBar(barW, lr.animFrame)
		progTxt = " checking"
	default:
		if stagePhase && fs.total > 0 {
			// Show the merge/verify pass's own progress instead of a full bar.
			p = float64(fs.stageBytes) / float64(fs.total)
			if p > 1 {
				p = 1
			}
		}
		bar = renderBar(barW, p, lr)
		progTxt = fmt.Sprintf(" %s/%s %s", humanBytes(fs.bytes), humanBytes(fs.total), percent(p))
		if stagePhase {
			verb := "verifying"
			switch fs.stage {
			case "merge":
				verb = "merging"
			case "merge+verify":
				verb = "merging+verifying"
			}
			progTxt = fmt.Sprintf(" %s %s", verb, percent(p))
		}
	}
	progress := bar + fit(progTxt, textW)

	// speed / eta
	now := time.Now()
	var speedTxt, etaTxt string
	stageETA := func(speed float64) string {
		if speed > 0 && fs.total > 0 && fs.stageBytes < fs.total {
			rem := float64(fs.total-fs.stageBytes) / speed
			return fmtDuration(time.Duration(rem) * time.Second)
		}
		return "—"
	}
	switch {
	case checking:
		// Show hashing throughput/ETA when the check reports byte progress;
		// indeterminate metadata checks have neither.
		if checkingProgress {
			fs.stageSamples, fs.stageSpeed = recordSpeed(fs.stageSamples, now, fs.stageBytes, speedWindow)
			speed := fs.stageSpeed
			if speed > 0 {
				speedTxt = fit(humanBytes(int64(speed))+"/s", lay.speedW)
			} else {
				speedTxt = fit("—", lay.speedW)
			}
			etaTxt = fit(stageETA(speed), lay.etaW)
		} else {
			speedTxt = fit("—", lay.speedW)
			etaTxt = fit("—", lay.etaW)
		}
	case fs.status != "downloading":
		// Finished/skipped/failed rows have no transfer speed or ETA; showing
		// one would only be the completion jump decaying to zero.
		speedTxt = fit("—", lay.speedW)
		etaTxt = fit("—", lay.etaW)
	case stagePhase:
		// Assembling/verifying report processed bytes via stageBytes; show
		// that phase's throughput and ETA.
		fs.stageSamples, fs.stageSpeed = recordSpeed(fs.stageSamples, now, fs.stageBytes, speedWindow)
		speed := fs.stageSpeed
		if speed > 0 {
			speedTxt = fit(humanBytes(int64(speed))+"/s", lay.speedW)
		} else {
			speedTxt = fit("—", lay.speedW)
		}
		etaTxt = fit(stageETA(speed), lay.etaW)
	default:
		// downloading: sliding-window average speed
		fs.dlSamples, fs.dlSpeed = recordSpeed(fs.dlSamples, now, fs.bytes, speedWindow)
		speed := fs.dlSpeed
		speedTxt = fit(humanBytes(int64(speed))+"/s", lay.speedW)
		eta := "—"
		if speed > 0 && fs.total > 0 && fs.bytes < fs.total {
			rem := float64(fs.total-fs.bytes) / speed
			eta = fmtDuration(time.Duration(rem) * time.Second)
		}
		etaTxt = fit(eta, lay.etaW)
	}

	return fmt.Sprintf("%s  %s  %s  %s  %s", status, name, progress, speedTxt, etaTxt)
}

func (lr *LiveRenderer) headerRow(lay rowLayout) string {
	parts := []string{
		fit(lr.bold("Status"), lay.statusW),
		fit(lr.bold("File"), lay.fileW),
		fit(lr.bold("Progress"), lay.progressW),
		fit(lr.bold("Speed"), lay.speedW),
		fit(lr.bold("ETA"), lay.etaW),
	}
	return strings.Join(parts, "  ")
}

// fit truncates s to at most w display columns (keeping ANSI sequences
// intact) and pads it with spaces to exactly w columns.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "")
	return pad(s, w)
}

func ellipsizeMiddle(s string, w int) string {
	if w <= 3 || utf8.RuneCountInString(s) <= w {
		return pad(s, w)
	}
	runes := []rune(s)
	half := (w - 3) / 2
	if 2*half+3 > len(runes) {
		return pad(s, w)
	}
	return pad(string(runes[:half])+"..."+string(runes[len(runes)-half:]), w)
}

func pad(s string, w int) string {
	// Measure printable width so ANSI color codes don't eat into the padding.
	r := ansi.StringWidth(s)
	if r >= w {
		return s
	}
	return s + strings.Repeat(" ", w-r)
}

func renderBar(width int, p float64, lr *LiveRenderer) string {
	if width < 3 {
		width = 3
	}
	filled := int(p * float64(width))
	if filled > width {
		filled = width
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
	return bar
}

// renderIndeterminateBar returns a fixed-width bar with a block sliding across
// the track. Used for phases without byte-level progress (e.g. a skip check
// that only performs metadata lookups).
func renderIndeterminateBar(width, frame int) string {
	if width < 3 {
		width = 3
	}
	seg := width / 4
	if seg < 1 {
		seg = 1
	}
	cycle := width + seg
	offset := frame % cycle
	if offset < 0 {
		offset = -offset
	}
	var b strings.Builder
	b.Grow(width * 3)
	for i := 0; i < width; i++ {
		if (i-offset+cycle)%cycle < seg {
			b.WriteString("█")
		} else {
			b.WriteString("░")
		}
	}
	return b.String()
}

func percent(p float64) string {
	return fmt.Sprintf("%3.0f%%", p*100)
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for n/div >= unit && exp < 6 {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func fmtDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int64(d.Seconds())
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h >= 100 {
		// Keep long ETAs within the fixed 9-column ETA field: "197d22h".
		days := h / 24
		if days > 999 {
			return ">999d"
		}
		return fmt.Sprintf("%dd%02dh", days, h%24)
	}
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func termSize() (int, int) {
	w, h, err := term.GetSize(int(os.Stdout.Fd()))
	if err != nil || w <= 0 || h <= 0 {
		return 100, 30
	}
	return w, h
}

func isInteractive() bool {
	return term.IsTerminal(int(os.Stdout.Fd()))
}

func ansiOkay() bool {
	if runtime.GOOS == "windows" {
		// On modern Windows 10+ terminals this is typically fine.
		// Fall back to plain output when TERM=dumb or NO_COLOR set.
	}
	return strings.ToLower(os.Getenv("TERM")) != "dumb"
}

func colorize(s, style string, lr *LiveRenderer) string {
	if lr.noColor || !lr.supports {
		return s
	}
	switch style {
	case "fg=green":
		return "\x1b[32m" + s + "\x1b[0m"
	case "fg=yellow":
		return "\x1b[33m" + s + "\x1b[0m"
	case "fg=red":
		return "\x1b[31m" + s + "\x1b[0m"
	case "fg=blue":
		return "\x1b[34m" + s + "\x1b[0m"
	case "fg=magenta":
		return "\x1b[35m" + s + "\x1b[0m"
	case "fg=cyan":
		return "\x1b[36m" + s + "\x1b[0m"
	default:
		return s
	}
}

func (lr *LiveRenderer) bold(s string) string {
	if lr.noColor || !lr.supports {
		return s
	}
	return "\x1b[1m" + s + "\x1b[0m"
}

func (lr *LiveRenderer) dim(s string) string {
	if lr.noColor || !lr.supports {
		return s
	}
	return "\x1b[2m" + s + "\x1b[0m"
}
