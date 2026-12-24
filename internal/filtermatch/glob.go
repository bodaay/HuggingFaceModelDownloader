// Copyright 2025
// SPDX-License-Identifier: Apache-2.0

package filtermatch

import "strings"

// HasGlobMeta reports whether pattern uses hf-CLI glob syntax (wildcards or a
// trailing directory separator, which selects everything inside that folder).
func HasGlobMeta(pattern string) bool {
	p := strings.ReplaceAll(pattern, "\\", "/")
	return strings.ContainsAny(p, "*?[") || strings.HasSuffix(p, "/")
}

// GlobMatch matches a repo-relative path against an hf-CLI style glob pattern
// (the semantics of huggingface_hub's allow_patterns/ignore_patterns, i.e.
// Python's fnmatchcase):
//   - '*' matches any sequence of characters, including '/';
//   - '?' matches any single character;
//   - '[...]' is a character class; a leading '!' negates it;
//   - matching is case-sensitive;
//   - backslashes are treated as path separators;
//   - a trailing '/' is treated as '/*'.
func GlobMatch(rel, pattern string) bool {
	rel = strings.ReplaceAll(rel, "\\", "/")
	pattern = strings.ReplaceAll(pattern, "\\", "/")
	if strings.HasSuffix(pattern, "/") {
		pattern += "*"
	}
	p := []rune(pattern)
	s := []rune(rel)

	// memo[pi][si]: 0 = unknown, 1 = match, 2 = no match
	memo := make([][]int8, len(p)+1)
	for i := range memo {
		memo[i] = make([]int8, len(s)+1)
	}

	var match func(pi, si int) bool
	match = func(pi, si int) bool {
		if memo[pi][si] != 0 {
			return memo[pi][si] == 1
		}
		ok := false
		switch {
		case pi == len(p):
			ok = si == len(s)
		case p[pi] == '*':
			j := pi + 1
			for j < len(p) && p[j] == '*' {
				j++
			}
			for k := si; k <= len(s); k++ {
				if match(j, k) {
					ok = true
					break
				}
			}
		case p[pi] == '?':
			ok = si < len(s) && match(pi+1, si+1)
		case p[pi] == '[':
			pred, consumed, valid := parseGlobClass(p[pi:])
			if !valid {
				// An unclosed '[' is matched literally.
				ok = si < len(s) && s[si] == '[' && match(pi+1, si+1)
			} else {
				ok = si < len(s) && pred(s[si]) && match(pi+consumed, si+1)
			}
		default:
			ok = si < len(s) && s[si] == p[pi] && match(pi+1, si+1)
		}
		if ok {
			memo[pi][si] = 1
		} else {
			memo[pi][si] = 2
		}
		return ok
	}
	return match(0, 0)
}

// parseGlobClass parses a [...] character class at the start of p. It returns
// the membership predicate, the number of pattern runes consumed, and whether
// a valid class (with closing ']') was found.
func parseGlobClass(p []rune) (func(rune) bool, int, bool) {
	i := 1
	neg := false
	if i < len(p) && p[i] == '!' {
		neg = true
		i++
	}
	start := i
	// A ']' immediately after '[' (or '[!') is a literal member.
	if i < len(p) && p[i] == ']' {
		i++
	}
	for i < len(p) && p[i] != ']' {
		i++
	}
	if i >= len(p) {
		return nil, 0, false
	}
	body := p[start:i]
	consumed := i + 1
	pred := func(r rune) bool {
		matched := false
		for j := 0; j < len(body); j++ {
			if j+2 < len(body) && body[j+1] == '-' {
				lo, hi := body[j], body[j+2]
				if lo <= r && r <= hi {
					matched = true
				}
				j += 2
				continue
			}
			if body[j] == r {
				matched = true
			}
		}
		if neg {
			return !matched
		}
		return matched
	}
	return pred, consumed, true
}
