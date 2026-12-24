// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package filtermatch

import "testing"

func TestGlobMatchHFSemantics(t *testing.T) {
	cases := []struct {
		rel, pattern string
		want         bool
	}{
		// hf download --include "UD-IQ3_XXS/*"
		{"UD-IQ3_XXS/model-00001-of-00002.gguf", "UD-IQ3_XXS/*", true},
		{"UD-IQ3_XXS/sub/model.gguf", "UD-IQ3_XXS/*", true}, // '*' crosses '/'
		{"UD-IQ3_XXS", "UD-IQ3_XXS/*", false},
		{"other/UD-IQ3_XXS/model.gguf", "UD-IQ3_XXS/*", false},
		// --include "*.gguf"
		{"a.gguf", "*.gguf", true},
		{"dir/a.gguf", "*.gguf", true},
		{"a.bin", "*.gguf", false},
		// Positional filenames are matched as full relative paths.
		{"dspark-Q8_0.gguf", "dspark-Q8_0.gguf", true},
		{"sub/dspark-Q8_0.gguf", "dspark-Q8_0.gguf", false},
		// Trailing '/' selects a folder and its contents.
		{"art/a.bin", "art/", true},
		{"art/sub/b.bin", "art/", true},
		{"artist/a.bin", "art/", false},
		// Character classes and '?' follow Python fnmatchcase.
		{"a", "[!b]", true},
		{"b", "[!b]", false},
		{"a", "[^b]", false}, // '^' is literal in fnmatchcase, not negation
		{"^", "[^b]", true},
		{"a", "a?c", false},
		{"abc", "a?c", true},
		{"Q4.gguf", "[A-Z]4.gguf", true},
		// Case-sensitive.
		{"ud-iq3_xxs/model.gguf", "UD-IQ3_XXS/*", false},
		// Backslashes are normalized as separators.
		{"dir\\file.gguf", "dir/file.gguf", true},
		// Unclosed '[' is literal.
		{"[x", "[x", true},
		{"", "", true},
	}
	for _, tc := range cases {
		if got := GlobMatch(tc.rel, tc.pattern); got != tc.want {
			t.Errorf("GlobMatch(%q, %q) = %v, want %v", tc.rel, tc.pattern, got, tc.want)
		}
	}
}

func TestHasGlobMeta(t *testing.T) {
	for _, p := range []string{"*.gguf", "a?b", "[ab]", "dir/"} {
		if !HasGlobMeta(p) {
			t.Errorf("HasGlobMeta(%q) = false, want true", p)
		}
	}
	for _, p := range []string{".md", "fp16", "q4_k_m", "tokenizer.json"} {
		if HasGlobMeta(p) {
			t.Errorf("HasGlobMeta(%q) = true, want false", p)
		}
	}
}
