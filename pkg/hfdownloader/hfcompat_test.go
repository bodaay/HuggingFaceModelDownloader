// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package hfdownloader

import (
	"context"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
)

func TestScanRepoHFIncludeExclude(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	files := map[string][]byte{
		"UD-IQ3_XXS/model-00001-of-00002.gguf": testPayload(128),
		"UD-IQ3_XXS/model-00002-of-00002.gguf": testPayload(128),
		"OTHER/model.gguf":                     testPayload(128),
		"dspark-DeepSeek-Q8_0.gguf":            testPayload(64),
		"mmproj-BF16.gguf":                     testPayload(64),
		"README.md":                            testPayload(16),
	}
	hub := &fakeHub{commit: commit, files: files, treeAcceptSHA: true, fileAcceptSHA: true}
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)

	scan := func(job Job) []string {
		job.Repo = "o/r"
		job.Revision = commit
		plan, err := scanRepo(context.Background(), srv.Client(), "", job, Settings{Endpoint: srv.URL})
		if err != nil {
			t.Fatalf("scanRepo: %v", err)
		}
		out := make([]string, 0, len(plan.Items))
		for _, it := range plan.Items {
			out = append(out, it.RelativePath)
		}
		sort.Strings(out)
		return out
	}

	all := []string{
		"OTHER/model.gguf",
		"README.md",
		"UD-IQ3_XXS/model-00001-of-00002.gguf",
		"UD-IQ3_XXS/model-00002-of-00002.gguf",
		"dspark-DeepSeek-Q8_0.gguf",
		"mmproj-BF16.gguf",
	}
	without := func(drop ...string) []string {
		skip := map[string]bool{}
		for _, d := range drop {
			skip[d] = true
		}
		out := make([]string, 0, len(all))
		for _, p := range all {
			if !skip[p] {
				out = append(out, p)
			}
		}
		return out
	}

	cases := []struct {
		name string
		job  Job
		want []string
	}{
		{
			name: "include folder glob",
			job:  Job{IncludePatterns: []string{"UD-IQ3_XXS/*"}},
			want: []string{
				"UD-IQ3_XXS/model-00001-of-00002.gguf",
				"UD-IQ3_XXS/model-00002-of-00002.gguf",
			},
		},
		{
			name: "include extension glob",
			job:  Job{IncludePatterns: []string{"*.gguf"}},
			want: without("README.md"),
		},
		{
			name: "positional filenames",
			job:  Job{IncludePatterns: []string{"dspark-DeepSeek-Q8_0.gguf", "mmproj-BF16.gguf", "README.md"}},
			want: []string{"README.md", "dspark-DeepSeek-Q8_0.gguf", "mmproj-BF16.gguf"},
		},
		{
			name: "exclude glob",
			job:  Job{Excludes: []string{"*.md"}},
			want: without("README.md"),
		},
		{
			name: "include and exclude globs",
			job:  Job{IncludePatterns: []string{"*.gguf"}, Excludes: []string{"mmproj*"}},
			want: without("README.md", "mmproj-BF16.gguf"),
		},
		{
			name: "legacy substring exclude",
			job:  Job{Excludes: []string{"README"}},
			want: without("README.md"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := scan(tc.job); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("items = %v, want %v", got, tc.want)
			}
		})
	}
}
