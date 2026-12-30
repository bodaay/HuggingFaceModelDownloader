// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"io"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/bodaay/HuggingFaceModelDownloader/pkg/hfdownloader"
)

// captureStdout redirects os.Stdout to a pipe for the duration of fn and
// returns everything written to it.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	fn()
	os.Stdout = orig
	_ = w.Close()
	out, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestLiveRendererNonInteractiveLogsTransitions(t *testing.T) {
	var ui *LiveRenderer
	out := captureStdout(t, func() {
		ui = NewLiveRenderer(hfdownloader.Job{Repo: "owner/repo"}, hfdownloader.Settings{})
		h := ui.Handler()
		h(hfdownloader.ProgressEvent{Event: "scan_start"})
		h(hfdownloader.ProgressEvent{Event: "file_start", Path: "a.bin", Total: 10})
		// Repeated phase events must be announced only once per file.
		h(hfdownloader.ProgressEvent{Event: "file_assemble", Path: "a.bin", Downloaded: 5})
		h(hfdownloader.ProgressEvent{Event: "file_assemble", Path: "a.bin", Downloaded: 10})
		h(hfdownloader.ProgressEvent{Event: "file_done", Path: "a.bin"})
		h(hfdownloader.ProgressEvent{Event: "done", Message: "completed"})
		ui.Close()
	})
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("plain output must not contain ANSI escapes, got %q", out)
	}
	for _, want := range []string{
		"Scanning owner/repo@main ...",
		"downloading: a.bin (10 bytes)",
		"assembling: a.bin",
		"done: a.bin",
		"completed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "assembling: a.bin"); n != 1 {
		t.Errorf("assembling logged %d times, want 1:\n%s", n, out)
	}
}

func TestLiveRendererRenderUpdatesInPlace(t *testing.T) {
	job := hfdownloader.Job{Repo: "owner/repo"}
	cfg := hfdownloader.Settings{Concurrency: 8, MaxActiveDownloads: 3}
	lr := &LiveRenderer{
		job:      job,
		cfg:      cfg,
		start:    time.Now(),
		files:    map[string]*fileState{},
		noColor:  true,
		supports: true,
	}
	lr.files["a.bin"] = &fileState{path: "a.bin", total: 100, bytes: 50, status: "downloading"}

	out := captureStdout(t, func() {
		lr.render()
		lr.render() // nothing changed: no output at all
	})
	if strings.Contains(out, "\x1b[2J") {
		t.Errorf("render must not clear the whole screen each frame:\n%q", out)
	}
	if n := strings.Count(out, "Repo: owner/repo"); n != 1 {
		t.Errorf("frame written %d times, want 1:\n%q", n, out)
	}
	for _, want := range []string{"\x1b[1;1H", "\x1b[6;1H", "\x1b[K"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%q", want, out)
		}
	}

	// Progress change: only the changed rows (totals + file row) are repainted.
	lr.files["a.bin"].bytes = 75
	out = captureStdout(t, func() { lr.render() })
	if strings.Contains(out, "\x1b[1;1H") || strings.Contains(out, "\x1b[5;1H") {
		t.Errorf("unchanged header rows were repainted:\n%q", out)
	}
	for _, want := range []string{"\x1b[3;1H", "\x1b[6;1H"} {
		if !strings.Contains(out, want) {
			t.Errorf("changed row %q missing:\n%q", want, out)
		}
	}
}

func TestLiveRendererSkippedRowsKeepStableOrder(t *testing.T) {
	lr := &LiveRenderer{
		job:      hfdownloader.Job{Repo: "owner/repo"},
		cfg:      hfdownloader.Settings{Concurrency: 8, MaxActiveDownloads: 3},
		start:    time.Now(),
		files:    map[string]*fileState{},
		noColor:  true,
		supports: true,
	}
	// Skipped files without a file_start event share the zero timestamp, so
	// only the path tie-break keeps their row order deterministic.
	for _, name := range []string{"d.bin", "a.bin", "c.bin", "b.bin"} {
		lr.files[name] = &fileState{path: name, total: 10, bytes: 10, status: "skip"}
	}

	renderFull := func() string {
		lr.lastLines = nil
		lr.lastWidth = 0
		return captureStdout(t, func() { lr.render() })
	}
	first := renderFull()
	for i := 0; i < 20; i++ {
		if out := renderFull(); out != first {
			t.Fatalf("render %d changed skipped row order:\nfirst:\n%q\nafter:\n%q", i, first, out)
		}
	}
	if strings.Index(first, "a.bin") > strings.Index(first, "b.bin") {
		t.Errorf("skipped rows not sorted by path tie-break:\n%q", first)
	}
}

func TestLiveRendererActiveRowsKeepStartOrder(t *testing.T) {
	lr := &LiveRenderer{
		job:      hfdownloader.Job{Repo: "owner/repo"},
		cfg:      hfdownloader.Settings{Concurrency: 8, MaxActiveDownloads: 3},
		start:    time.Now(),
		files:    map[string]*fileState{},
		noColor:  true,
		supports: true,
	}
	lr.apply(hfdownloader.ProgressEvent{Event: "plan_item", Path: "first.bin", Total: 100})
	lr.apply(hfdownloader.ProgressEvent{Event: "plan_item", Path: "second.bin", Total: 100})
	lr.apply(hfdownloader.ProgressEvent{Event: "file_start", Path: "first.bin", Total: 100})
	lr.apply(hfdownloader.ProgressEvent{Event: "file_start", Path: "second.bin", Total: 100})
	// The second file has more progress; rows must still follow start order.
	lr.apply(hfdownloader.ProgressEvent{Event: "file_progress", Path: "first.bin", Downloaded: 10})
	lr.apply(hfdownloader.ProgressEvent{Event: "file_progress", Path: "second.bin", Downloaded: 90})

	out := captureStdout(t, func() { lr.render() })
	i1 := strings.Index(out, "first.bin")
	i2 := strings.Index(out, "second.bin")
	if i1 < 0 || i2 < 0 || i1 > i2 {
		t.Fatalf("active rows should follow start order, got:\n%q", out)
	}
}

func TestLiveRendererCheckingStatus(t *testing.T) {
	lr := &LiveRenderer{
		job:      hfdownloader.Job{Repo: "owner/repo"},
		cfg:      hfdownloader.Settings{Concurrency: 8, MaxActiveDownloads: 3},
		start:    time.Now(),
		files:    map[string]*fileState{},
		noColor:  true,
		supports: true,
	}
	lr.apply(hfdownloader.ProgressEvent{Event: "plan_item", Path: "a.bin", Total: 100})
	lr.apply(hfdownloader.ProgressEvent{Event: "file_check", Path: "a.bin", Total: 100})

	out := captureStdout(t, func() { lr.render() })
	if !strings.Contains(out, "checking") || !strings.Contains(out, "a.bin") {
		t.Fatalf("checking row not shown:\n%q", out)
	}
	started := lr.files["a.bin"].started
	if started.IsZero() {
		t.Fatal("file_check should stamp started")
	}

	// Moving on to the actual download keeps the row's start timestamp.
	lr.apply(hfdownloader.ProgressEvent{Event: "file_start", Path: "a.bin", Total: 100})
	if !lr.files["a.bin"].started.Equal(started) {
		t.Error("file_start changed the started timestamp set by file_check")
	}

	// A skipped file leaves the active region with a finish timestamp.
	lr.apply(hfdownloader.ProgressEvent{Event: "file_done", Path: "a.bin", Message: "skip (size match)"})
	if lr.files["a.bin"].finished.IsZero() {
		t.Error("file_done should stamp finished")
	}
	lr.lastLines = nil
	out = captureStdout(t, func() { lr.render() })
	if strings.Contains(out, "checking") {
		t.Errorf("checking row should be gone after skip:\n%q", out)
	}
	if !strings.Contains(out, "skip") {
		t.Errorf("skipped row missing:\n%q", out)
	}
}

func TestLiveRendererCheckingProgress(t *testing.T) {
	// Indeterminate bar moves between frames and keeps the requested width.
	bar0 := renderIndeterminateBar(20, 0)
	bar1 := renderIndeterminateBar(20, 1)
	if bar0 == bar1 {
		t.Fatal("indeterminate bar did not move between frames")
	}
	for _, b := range []string{bar0, bar1} {
		if n := len([]rune(b)); n != 20 {
			t.Errorf("indeterminate bar width = %d runes, want 20", n)
		}
		if !strings.Contains(b, "█") || !strings.Contains(b, "░") {
			t.Errorf("indeterminate bar missing fill/track chars: %q", b)
		}
	}

	lr := &LiveRenderer{
		job:      hfdownloader.Job{Repo: "owner/repo"},
		cfg:      hfdownloader.Settings{Concurrency: 8, MaxActiveDownloads: 3},
		start:    time.Now(),
		files:    map[string]*fileState{},
		noColor:  true,
		supports: true,
	}
	lr.apply(hfdownloader.ProgressEvent{Event: "plan_item", Path: "a.bin", Total: 100})
	lr.apply(hfdownloader.ProgressEvent{Event: "file_check", Path: "a.bin", Total: 100})

	out1 := captureStdout(t, func() { lr.render() })
	out2 := captureStdout(t, func() { lr.render() })
	if !strings.Contains(out1, "checking") || !strings.Contains(out2, "checking") {
		t.Fatalf("checking row missing:\n%q\n%q", out1, out2)
	}
	if out2 == "" || out1 == out2 {
		t.Errorf("checking row should animate between frames")
	}
	if start := strings.Index(out1, "\x1b[6;1H"); start >= 0 {
		rest := out1[start:]
		if end := strings.Index(rest, "\x1b[K"); end > 0 {
			if row := rest[:end]; strings.Contains(row, "%") {
				t.Errorf("indeterminate checking row should not show a percentage: %q", row)
			}
		}
	}

	// When the check reports hashed bytes, show real percentage progress.
	lr.apply(hfdownloader.ProgressEvent{Event: "file_check", Path: "a.bin", Total: 100, Downloaded: 40})
	out3 := captureStdout(t, func() { lr.render() })
	if !strings.Contains(out3, "checking") || !strings.Contains(out3, "40%") {
		t.Errorf("real check progress missing:\n%q", out3)
	}
}

func TestLiveRendererColumnLayout(t *testing.T) {
	lr := &LiveRenderer{
		job:      hfdownloader.Job{Repo: "owner/repo"},
		cfg:      hfdownloader.Settings{Concurrency: 8, MaxActiveDownloads: 3},
		start:    time.Now(),
		files:    map[string]*fileState{},
		noColor:  true,
		supports: true,
	}
	const lw = 160
	lay := computeRowLayout(lw)
	now := time.Now()
	down := &fileState{
		path:   "Mix-256G/DeepSeek-V4.1-Flash-1214-abliterated-Mix-256G-00002-of-00007.gguf",
		total:  100 << 30,
		bytes:  1 << 30,
		status: "downloading",
		// Two seconds ago it had 65 KiB less -> ~32.5 KiB/s over the window.
		dlSamples: []speedPoint{{t: now.Add(-2 * time.Second), bytes: (1 << 30) - 65*1024}},
	}
	skip := &fileState{path: ".gitattributes", total: 3072, bytes: 3072, status: "skip"}
	widest := &fileState{path: "max.bin", total: 1023*1024 + 900, bytes: 1023*1024 + 900, status: "skip"}
	check := &fileState{path: "check.bin", total: 1000, status: "checking"}

	for name, fs := range map[string]*fileState{"downloading": down, "skip": skip, "max": widest, "checking": check} {
		row := renderFileRow(fs, lay, lr)
		if got := ansi.StringWidth(row); got != lw {
			t.Errorf("%s row width = %d, want %d: %q", name, got, lw, row)
		}
	}
	if h := lr.headerRow(lay); ansi.StringWidth(h) != lw {
		t.Errorf("header width = %d, want %d", ansi.StringWidth(h), lw)
	}

	// Values must not be clipped at realistic terminal widths.
	downRow := renderFileRow(down, lay, lr)
	for _, want := range []string{"1.00 GiB/100.00 GiB", "KiB/s"} {
		if !strings.Contains(downRow, want) {
			t.Errorf("downloading row missing %q: %q", want, downRow)
		}
	}
	if row := renderFileRow(skip, lay, lr); !strings.Contains(row, "3.00 KiB/3.00 KiB 100%") {
		t.Errorf("skip row progress clipped: %q", row)
	}
	if row := renderFileRow(widest, lay, lr); !strings.Contains(row, "1023.88 KiB/1023.88 KiB 100%") {
		t.Errorf("widest progress text clipped: %q", row)
	}

	// Long ETAs stay within the fixed ETA column width.
	if got := fmtDuration(4750 * time.Hour); got != "197d22h" {
		t.Errorf("fmtDuration(4750h) = %q, want 197d22h", got)
	}
	if got := fmtDuration(200000 * time.Hour); got != ">999d" {
		t.Errorf("fmtDuration(200000h) = %q, want >999d", got)
	}
	if got := fmtDuration(99*time.Hour + 59*time.Minute + 59*time.Second); got != "99:59:59" {
		t.Errorf("fmtDuration(99:59:59) = %q", got)
	}
}

func TestLiveRendererSpeedDisplayByStatus(t *testing.T) {
	lr := &LiveRenderer{noColor: true, supports: true, files: map[string]*fileState{}}
	lay := computeRowLayout(160)

	// Finished/skipped rows must not show a decaying fake transfer speed.
	skip := &fileState{path: "a.bin", total: 100, bytes: 100, status: "skip"}
	row := renderFileRow(skip, lay, lr)
	if strings.Contains(row, "B/s") {
		t.Errorf("skip row should not show a speed: %q", row)
	}
	if got := strings.Count(row, "—"); got != 2 {
		t.Errorf("skip row should show dashes for speed and ETA, got %d: %q", got, row)
	}

	// Checking with hashing progress shows hashing throughput and ETA.
	check := &fileState{
		path:         "b.bin",
		total:        100,
		status:       "checking",
		stageBytes:   50,
		stageSamples: []speedPoint{{t: time.Now().Add(-2 * time.Second), bytes: 0}},
	}
	row = renderFileRow(check, lay, lr)
	if !strings.Contains(row, "B/s") {
		t.Errorf("checking row with hash progress should show hashing speed: %q", row)
	}
	if !strings.Contains(row, "00:02") {
		t.Errorf("checking row with hash progress should show ETA: %q", row)
	}

	// Indeterminate checking (no byte progress) has no speed or ETA.
	checkNoProgress := &fileState{path: "c.bin", total: 100, status: "checking"}
	row = renderFileRow(checkNoProgress, lay, lr)
	if strings.Contains(row, "B/s") {
		t.Errorf("indeterminate checking row should not show a speed: %q", row)
	}
	if got := strings.Count(row, "—"); got != 2 {
		t.Errorf("indeterminate checking row should show dashes, got %d: %q", got, row)
	}

	// Merge/verify phases report processed bytes and now show speed and ETA.
	for _, stage := range []string{"merge", "merge+verify", "verify"} {
		st := &fileState{
			path:         "stage.bin",
			total:        1000,
			bytes:        1000,
			status:       "downloading",
			stage:        stage,
			stageBytes:   500,
			stageSamples: []speedPoint{{t: time.Now().Add(-2 * time.Second), bytes: 100}},
		}
		row = renderFileRow(st, lay, lr)
		if !strings.Contains(row, "B/s") {
			t.Errorf("%s row should show processing speed: %q", stage, row)
		}
		if !strings.Contains(row, "00:02") {
			t.Errorf("%s row should show ETA: %q", stage, row)
		}
	}
}

func TestHumanBytesTwoDecimals(t *testing.T) {
	cases := map[int64]string{
		512:                "512 B",
		33280:              "32.50 KiB",
		1024 * 1024:        "1.00 MiB",
		1024 * 1024 * 1024: "1.00 GiB",
	}
	for n, want := range cases {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestRecordSpeedWindowIsStable(t *testing.T) {
	base := time.Unix(1000, 0)
	var samples []speedPoint
	var rate float64
	// Steady ~1 MiB/s sampled every 100ms for 5 seconds.
	for i := 0; i <= 50; i++ {
		now := base.Add(time.Duration(i) * 100 * time.Millisecond)
		samples, rate = recordSpeed(samples, now, int64(i)*100*1024, speedWindow)
	}
	if math.Abs(rate-1024*1024) > 1024*1024*0.05 {
		t.Fatalf("steady rate = %.0f B/s, want ~1 MiB/s", rate)
	}

	// A one-tick 2 MiB burst is spread over the window instead of spiking.
	burstBytes := int64(51)*100*1024 + 2*1024*1024
	samples, rate = recordSpeed(samples, base.Add(5100*time.Millisecond), burstBytes, speedWindow)
	if rate < 1200*1024 || rate > 2400*1024 {
		t.Errorf("burst rate = %.0f B/s, want smoothed in 1.2-2.4 MiB/s", rate)
	}

	// Stalled for longer than the window -> speed decays to 0.
	samples, rate = recordSpeed(samples, base.Add(9*time.Second), burstBytes, speedWindow)
	if rate != 0 {
		t.Errorf("stalled rate = %.0f B/s, want 0", rate)
	}
}

func TestLiveRendererErrorMarksFailedFile(t *testing.T) {
	lr := &LiveRenderer{
		job:      hfdownloader.Job{Repo: "owner/repo"},
		cfg:      hfdownloader.Settings{Concurrency: 8, MaxActiveDownloads: 3},
		start:    time.Now(),
		files:    map[string]*fileState{},
		noColor:  true,
		supports: true,
	}
	lr.apply(hfdownloader.ProgressEvent{Event: "plan_item", Path: "a.bin", Total: 100})
	lr.apply(hfdownloader.ProgressEvent{Event: "file_start", Path: "a.bin", Total: 100})
	lr.apply(hfdownloader.ProgressEvent{Event: "retry", Path: "a.bin", Attempt: 1, Message: "timeout"})
	lr.apply(hfdownloader.ProgressEvent{Event: "error", Path: "a.bin", Message: "download a.bin: timeout"})

	fs := lr.files["a.bin"]
	if fs.status != "error" {
		t.Fatalf("status = %q, want error", fs.status)
	}
	if fs.finished.IsZero() {
		t.Error("error should stamp finished")
	}
	if _, ok := lr.files[""]; ok {
		t.Error("per-file error created a blank-path entry")
	}

	// Process-level errors without a path must not create a blank row either.
	lr.apply(hfdownloader.ProgressEvent{Event: "error", Message: "process failure"})
	if _, ok := lr.files[""]; ok {
		t.Error("pathless error created a blank-path entry")
	}
	if lr.files["a.bin"].status != "error" {
		t.Error("pathless error changed an unrelated file row")
	}

	out := captureStdout(t, func() { lr.render() })
	if !strings.Contains(out, "error") || !strings.Contains(out, "a.bin") {
		t.Errorf("failed file row missing:\n%q", out)
	}
	if strings.Contains(out, "retry") {
		t.Errorf("failed row still shows retry:\n%q", out)
	}
}

func TestLiveRendererCloseRestoresScreenAndPrintsSummary(t *testing.T) {
	loopDone := make(chan struct{})
	close(loopDone) // no loop goroutine in unit tests
	lr := &LiveRenderer{
		job:       hfdownloader.Job{Repo: "owner/repo"},
		cfg:       hfdownloader.Settings{},
		start:     time.Now(),
		done:      make(chan struct{}),
		loopDone:  loopDone,
		files:     map[string]*fileState{},
		noColor:   true,
		supports:  true,
		altScreen: true,
		hideCur:   true,
		doneMsg:   "download complete (downloaded 1, skipped 0)",
	}
	lr.files["a.bin"] = &fileState{path: "a.bin", total: 10, bytes: 10, status: "done"}

	out := captureStdout(t, func() { lr.Close() })
	leave := strings.Index(out, "\x1b[?25h\x1b[?1049l")
	if leave < 0 {
		t.Fatalf("Close did not leave the alternate screen and restore the cursor: %q", out)
	}
	if !strings.Contains(out[leave:], "download complete (downloaded 1, skipped 0)") {
		t.Errorf("final summary missing after leaving the alternate screen: %q", out)
	}
	// Close must be idempotent.
	if second := captureStdout(t, func() { lr.Close() }); second != "" {
		t.Errorf("second Close wrote %q, want nothing", second)
	}
}

func TestLiveRendererCloseInterruptedSummary(t *testing.T) {
	loopDone := make(chan struct{})
	close(loopDone)
	lr := &LiveRenderer{
		job:       hfdownloader.Job{Repo: "owner/repo"},
		cfg:       hfdownloader.Settings{},
		start:     time.Now(),
		done:      make(chan struct{}),
		loopDone:  loopDone,
		files:     map[string]*fileState{},
		noColor:   true,
		supports:  true,
		altScreen: true,
		hideCur:   true,
	}
	lr.files["a.bin"] = &fileState{path: "a.bin", total: 10, bytes: 5, status: "downloading"}
	lr.files["b.bin"] = &fileState{path: "b.bin", total: 10, status: "error"}
	lr.files["c.bin"] = &fileState{path: "c.bin", total: 10, status: "error"}

	out := captureStdout(t, func() { lr.Close() })
	if !strings.Contains(out, "stopped:") || !strings.Contains(out, "2 failed") {
		t.Errorf("interrupted summary missing accurate failure count: %q", out)
	}
}
