// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package hfdownloader

import (
	"fmt"
	"time"
)

// Job defines what to download from the HuggingFace Hub.
//
// A Job specifies the repository, revision, and optional filters for selecting
// which files to download. The Repo field is required and must be in
// "owner/name" format (e.g., "TheBloke/Mistral-7B-Instruct-v0.2-GGUF").
//
// Example:
//
//	job := hfdownloader.Job{
//	    Repo:     "TheBloke/Mistral-7B-Instruct-v0.2-GGUF",
//	    Revision: "main",
//	    Filters:  []string{"q4_k_m"},
//	}
type Job struct {
	// Repo is the repository ID in "owner/name" format.
	// This field is required.
	//
	// Examples:
	//   - "TheBloke/Mistral-7B-Instruct-v0.2-GGUF"
	//   - "meta-llama/Llama-2-7b"
	//   - "facebook/flores" (dataset)
	Repo string

	// IsDataset indicates this is a dataset repo, not a model.
	// When true, the HuggingFace datasets API is used instead of the models API.
	IsDataset bool

	// Revision is the branch, tag, or commit SHA to download.
	// If empty, defaults to "main".
	//
	// Examples:
	//   - "main" (default branch)
	//   - "v1.0" (tag)
	//   - "abc123" (commit SHA)
	Revision string

	// Filters specify which LFS files to download, matched case-insensitively.
	// If empty, all files are downloaded.
	//
	// Each filter is matched as a substring against file names. A file is
	// included if it contains any of the filter strings.
	//
	// Examples:
	//   - []string{"q4_0"} matches "model.Q4_0.gguf"
	//   - []string{"q4_k_m", "q5_k_m"} matches either quantization
	//   - []string{"gguf"} matches all GGUF files
	Filters []string

	// Excludes specify patterns to exclude from download.
	// Files matching any exclude pattern will be skipped, even if they match a filter.
	// Excludes are applied after filters/includes.
	//
	// Patterns containing glob wildcards (*, ?, [...]) or ending with "/" are
	// matched against the repo-relative path with hf-CLI style fnmatch
	// semantics (case-sensitive; '*' matches across '/'). Other patterns keep
	// the legacy case-insensitive substring matching on the path or file name.
	//
	// Examples:
	//   - []string{".md"} excludes all markdown files
	//   - []string{"fp16", "fp32"} excludes full precision models
	//   - []string{"onnx"} excludes ONNX format files
	//   - []string{"*.bin"} excludes all .bin files (glob, hf CLI style)
	//
	// Credits: Feature suggested by jeroenkroese (#41)
	Excludes []string

	// IncludePatterns is an hf-CLI style allow list of glob patterns matched
	// against repo-relative paths (Python fnmatchcase semantics: '*' matches
	// across '/', '?' matches one rune, '[...]' is a character class, matching
	// is case-sensitive, and a trailing '/' selects everything in that
	// folder). When non-empty, only files matching at least one pattern are
	// downloaded; unlike Filters, unmatched supporting files are not kept
	// automatically.
	//
	// The CLI populates this from `--include` and from positional filenames
	// (`download REPO FILE...`).
	IncludePatterns []string

	// ExactMatch controls how Filters are matched. When false (the default),
	// each filter is matched as a case-insensitive substring (see Filters).
	// When true, a filter matches only when it equals a whole delimiter-bounded
	// segment of the file name (segments are split on '-', '.', and spaces;
	// underscores stay within a segment). This lets a filter like "q6_k" select
	// "model-Q6_K.gguf" without also matching "model-UD-Q6_K_XL.gguf".
	//
	// Excludes are always matched as substrings, regardless of this setting.
	ExactMatch bool

	// Shards limits split files ("model-00042-of-00185.safetensors") to the
	// given shard numbers, e.g. "1-100" or "1-50,120-185" (github issue #90):
	// download a large model in batches. Files that aren't split are not
	// affected. Combines with Filters.
	Shards string

	// AppendFilterSubdir puts each filter's matched files in a subdirectory
	// named after the filter. Useful for organizing multiple quantizations.
	//
	// When true, a file matching filter "q4_0" would be saved as:
	//   <output>/<repo>/q4_0/<filename>
	// Instead of:
	//   <output>/<repo>/<filename>
	AppendFilterSubdir bool
}

// Settings configures download behavior.
//
// All fields have sensible defaults. CacheDir specifies where the
// HuggingFace cache structure will be created.
//
// Example with defaults:
//
//	cfg := hfdownloader.Settings{
//	    CacheDir: "~/.cache/huggingface",
//	}
//
// Example with full configuration:
//
//	cfg := hfdownloader.Settings{
//	    CacheDir:           "~/.cache/huggingface",
//	    Concurrency:        8,
//	    MaxActiveDownloads: 4,
//	    MultipartThreshold: "32MiB",
//	    Verify:             "sha256",
//	    Retries:            4,
//	    Token:              os.Getenv("HF_TOKEN"),
//	}
type Settings struct {
	// CacheDir is the HuggingFace cache root directory.
	// Downloads use the official HF Hub cache structure:
	//   <CacheDir>/hub/models--<owner>--<repo>/blobs/
	//   <CacheDir>/hub/models--<owner>--<repo>/snapshots/<commit>/
	// With a friendly view at:
	//   <CacheDir>/models/<owner>/<repo>/
	//
	// If empty, defaults to ~/.cache/huggingface (or HF_HOME env var).
	CacheDir string

	// StaleTimeout is the duration after which an incomplete download
	// with no writes is considered stale and can be taken over by
	// another process. Accepts duration strings: "5m", "10m", "1h".
	// If empty, defaults to "5m".
	StaleTimeout string

	// OutputDir is DEPRECATED. Use CacheDir instead.
	// If set, falls back to legacy flat directory structure for compatibility.
	// Will be removed in a future version.
	OutputDir string

	// Concurrency is the number of parallel HTTP connections per file
	// when using multipart downloads. Higher values can improve speed
	// on fast networks but increase memory usage.
	// If <= 0, defaults to 8.
	Concurrency int

	// MaxActiveDownloads limits how many files download simultaneously.
	// This controls overall parallelism across all files in a job.
	// If <= 0, defaults to GOMAXPROCS (number of CPU cores).
	MaxActiveDownloads int

	// MultipartThreshold is the minimum file size to use multipart downloads.
	// Files smaller than this are downloaded in a single request.
	// Accepts human-readable sizes: "32MiB", "256MB", "1GiB", etc.
	// If empty, defaults to "256MiB".
	MultipartThreshold string

	// Verify selects post-download verification for files that do NOT carry a
	// content hash in the plan. Any file with a known SHA256 — every LFS file,
	// plus any a mirror annotates — is ALWAYS verified by SHA-256 regardless of
	// this setting. (This also covers every multipart download, since range
	// requests are only used for LFS files.)
	//
	// Options:
	//   - "none":   No extra verification (fastest)
	//   - "size":   Verify the file size matches expected (default, fast)
	//   - "etag" / "sha256": Fetch the server's content hash via a HEAD request
	//     and verify it; if the server exposes no hash, fall back to a size
	//     check (so neither mode is ever a silent no-op).
	Verify string

	// Retries is the maximum number of retry attempts per HTTP request.
	// Each retry uses exponential backoff with jitter.
	// If <= 0, defaults to 4.
	Retries int

	// BackoffInitial is the initial delay before the first retry.
	// Accepts duration strings: "400ms", "1s", "2s", etc.
	// If empty, defaults to "400ms".
	BackoffInitial string

	// BackoffMax is the maximum delay between retries.
	// The actual delay grows exponentially but caps at this value.
	// If empty, defaults to "10s".
	BackoffMax string

	// LinkMode controls how the HF cache's snapshot and friendly-view
	// entries refer to downloaded blobs: "auto" (default; symlink, else
	// hardlink, else copy), "symlink", "hardlink" or "copy".
	LinkMode string

	// HTTP2 enables HTTP/2 multiplexing. By default the downloader uses
	// HTTP/1.1 so each concurrent range request gets its own TCP connection
	// (and congestion window), which usually gives much higher throughput
	// for large files on high-latency/lossy links than multiplexing all
	// requests over a single HTTP/2 connection.
	HTTP2 bool

	// StallTimeout abandons and retries a transfer that delivers no data for
	// this long (e.g. a connection that stays open but stops sending).
	// Accepts duration strings: "60s", "2m". "0" disables the watchdog.
	// If empty, defaults to "60s".
	StallTimeout string

	// Token is the HuggingFace access token for private or gated repos.
	// Get yours at: https://huggingface.co/settings/tokens
	// Can also be set via HF_TOKEN environment variable.
	Token string

	// Endpoint is the base URL for HuggingFace Hub API.
	// Use this to specify a custom mirror or enterprise endpoint.
	// If empty, defaults to "https://huggingface.co".
	//
	// Examples:
	//   - "https://huggingface.co" (default)
	//   - "https://hf-mirror.com" (China mirror)
	//   - "https://your-enterprise.com/hf" (enterprise)
	//
	// Credits: Feature suggested by windtail (#38)
	Endpoint string

	// NoManifest disables writing the hfd.yaml manifest file after download.
	// By default, a manifest is always written to the friendly view directory.
	NoManifest bool

	// NoFriendlyView disables creating the friendly view symlinks (models/, datasets/).
	// When set, only the HF cache structure (hub/) is created.
	// This also skips writing the rebuild.sh script since there's nothing to rebuild.
	NoFriendlyView bool

	// Command is the CLI command string used to initiate this download.
	// If set, it will be included in the manifest file (hfd.yaml).
	// The token is automatically stripped from the command for security.
	// Used internally by the CLI; library users typically don't set this.
	Command string

	// Proxy configures HTTP/HTTPS/SOCKS5 proxy settings for downloads.
	// If nil or empty, falls back to environment variables (HTTP_PROXY, etc).
	//
	// Example configurations:
	//   - HTTP proxy: &ProxyConfig{URL: "http://proxy:8080"}
	//   - SOCKS5 proxy: &ProxyConfig{URL: "socks5://proxy:1080"}
	//   - With auth: &ProxyConfig{URL: "http://proxy:8080", Username: "user", Password: "pass"}
	//   - Disable env proxy: &ProxyConfig{NoEnvProxy: true}
	Proxy *ProxyConfig
}

// ProgressEvent represents a progress update during download.
//
// Events are emitted throughout the download process to allow for
// progress display, logging, or integration with other systems.
//
// The Event field indicates the type of event:
//   - "scan_start": Repository scanning has begun
//   - "plan_item": A file has been added to the download plan
//   - "file_check": Local skip check has started for a file
//   - "file_start": Download of a file has started
//   - "file_progress": Periodic progress update during download
//   - "file_done": File download complete (check Message for "skip" info)
//   - "retry": A retry attempt is being made
//   - "error": An error occurred (Path is set for per-file failures)
//   - "done": All downloads complete
type ProgressEvent struct {
	// Time is when the event occurred (UTC).
	Time time.Time `json:"time"`

	// Level is the log level: "debug", "info", "warn", "error".
	// Empty defaults to "info".
	Level string `json:"level,omitempty"`

	// Event is the event type identifier.
	Event string `json:"event"`

	// Repo is the repository being processed.
	Repo string `json:"repo,omitempty"`

	// Revision is the branch/tag/commit being downloaded.
	Revision string `json:"revision,omitempty"`

	// Path is the relative file path within the repository.
	Path string `json:"path,omitempty"`

	// Bytes is the number of bytes in the current progress update.
	// Used in "file_progress" events.
	Bytes int64 `json:"bytes,omitempty"`

	// Total is the total expected size in bytes.
	Total int64 `json:"total,omitempty"`

	// Downloaded is the cumulative bytes processed so far in the current
	// phase: downloaded bytes for "file_progress", assembled/hashed bytes for
	// "file_assemble"/"file_verify", and bytes hashed for local skip check
	// progress events ("file_check").
	Downloaded int64 `json:"downloaded,omitempty"`

	// Attempt is the retry attempt number (1-based).
	// Only set in "retry" events.
	Attempt int `json:"attempt,omitempty"`

	// Message contains additional context or error details.
	// For "file_done" events, may contain "skip (reason)" if skipped.
	Message string `json:"message,omitempty"`

	// IsLFS indicates whether this file is stored in Git LFS.
	IsLFS bool `json:"isLfs,omitempty"`
}

// ProgressFunc is a callback for receiving progress events.
//
// Implement this to display progress in a UI, log events, or track downloads.
// The callback is invoked from multiple goroutines and should be thread-safe.
//
// Example:
//
//	progress := func(e hfdownloader.ProgressEvent) {
//	    switch e.Event {
//	    case "file_start":
//	        fmt.Printf("Downloading: %s\n", e.Path)
//	    case "file_done":
//	        fmt.Printf("Complete: %s\n", e.Path)
//	    case "error":
//	        fmt.Printf("Error: %s\n", e.Message)
//	    }
//	}
type ProgressFunc func(ProgressEvent)

// DefaultSettings returns Settings with sensible defaults filled in.
//
// Use this as a starting point and override specific fields:
//
//	cfg := hfdownloader.DefaultSettings()
//	cfg.CacheDir = "/custom/path"
//	cfg.Token = os.Getenv("HF_TOKEN")
func DefaultSettings() Settings {
	return Settings{
		CacheDir:           "", // Empty = use DefaultCacheDir()
		StaleTimeout:       "5m",
		Concurrency:        8,
		MaxActiveDownloads: 4,
		MultipartThreshold: "256MiB",
		Verify:             "size",
		Retries:            4,
		BackoffInitial:     "400ms",
		BackoffMax:         "10s",
	}
}

// BuildHFCache creates an HFCache from Settings.
// This is the recommended way to get a cache instance.
func (s Settings) BuildHFCache() (*HFCache, error) {
	staleTimeout := DefaultStaleTimeout
	if s.StaleTimeout != "" {
		var err error
		staleTimeout, err = time.ParseDuration(s.StaleTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid stale-timeout %q: %w", s.StaleTimeout, err)
		}
	}
	mode, err := ParseLinkMode(s.LinkMode)
	if err != nil {
		return nil, err
	}
	c := NewHFCache(s.CacheDir, staleTimeout)
	c.LinkMode = mode
	return c, nil
}
