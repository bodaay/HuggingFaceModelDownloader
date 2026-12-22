// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/bodaay/HuggingFaceModelDownloader/pkg/hfdownloader"
)

func TestFinalize_HFFilenames(t *testing.T) {
	ro := &RootOpts{}
	j, _, err := finalize(nil, ro,
		[]string{"owner/repo", "dspark-Q8_0.gguf", "mmproj-BF16.gguf"},
		&hfdownloader.Job{}, &hfdownloader.Settings{},
		false, "", "", "", "", "", false)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	if j.Repo != "owner/repo" {
		t.Errorf("Repo = %q", j.Repo)
	}
	want := []string{"dspark-Q8_0.gguf", "mmproj-BF16.gguf"}
	if !reflect.DeepEqual(j.IncludePatterns, want) {
		t.Errorf("IncludePatterns = %v, want %v", j.IncludePatterns, want)
	}
}

func TestFinalize_HFSubfolderArgument(t *testing.T) {
	ro := &RootOpts{}
	j, _, err := finalize(nil, ro,
		[]string{"owner/repo", "art/"},
		&hfdownloader.Job{}, &hfdownloader.Settings{},
		false, "", "", "", "", "", false)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	want := []string{"art/**"}
	if !reflect.DeepEqual(j.IncludePatterns, want) {
		t.Errorf("IncludePatterns = %v, want %v", j.IncludePatterns, want)
	}
}

func TestFinalize_HFFolderConflictsWithInclude(t *testing.T) {
	ro := &RootOpts{}
	_, _, err := finalize(nil, ro,
		[]string{"owner/repo", "art/"},
		&hfdownloader.Job{IncludePatterns: []string{"*.bin"}}, &hfdownloader.Settings{},
		false, "", "", "", "", "", false)
	if err == nil || !strings.Contains(err.Error(), "cannot combine") {
		t.Fatalf("err = %v, want folder/include conflict error", err)
	}
}

func TestFinalize_HFFilenamesIgnoreIncludeExclude(t *testing.T) {
	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	ro := &RootOpts{}
	j, _, finErr := finalize(nil, ro,
		[]string{"owner/repo", "a.gguf"},
		&hfdownloader.Job{
			IncludePatterns: []string{"*.bin"},
			Excludes:        []string{"*.md"},
		},
		&hfdownloader.Settings{},
		false, "", "", "", "", "", false)
	os.Stderr = oldStderr
	_ = w.Close()
	warn, _ := io.ReadAll(r)
	_ = r.Close()
	if finErr != nil {
		t.Fatalf("finalize: %v", finErr)
	}
	if want := []string{"a.gguf"}; !reflect.DeepEqual(j.IncludePatterns, want) {
		t.Errorf("IncludePatterns = %v, want %v", j.IncludePatterns, want)
	}
	if len(j.Excludes) != 0 {
		t.Errorf("Excludes = %v, want cleared", j.Excludes)
	}
	if !strings.Contains(string(warn), "ignoring") {
		t.Errorf("expected warning about ignored patterns, got %q", warn)
	}
}

func TestDownloadRepoTypeValidation(t *testing.T) {
	ro := &RootOpts{}
	cmd := newDownloadCmd(context.Background(), ro)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"owner/repo", "--repo-type", "space", "--dry-run"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "unsupported --repo-type") {
		t.Fatalf("err = %v, want unsupported repo type error", err)
	}
}
