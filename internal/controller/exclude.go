package controller

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// excluder has the patterns of a library, split at the slashes.
type excluder [][]string

func newExcluder(patterns []string) (excluder, error) {
	var e excluder
	for _, p := range patterns {
		parts := strings.Split(strings.ToLower(p), "/")
		for _, part := range parts {
			// Match also reports a mistake behind the first difference.
			if _, err := path.Match(part, ""); err != nil || part == "" {
				return nil, fmt.Errorf("exclude: %q is not a valid pattern", p)
			}
		}
		if len(parts) == 1 {
			parts = []string{"**", parts[0]} // a name in any folder
		}
		e = append(e, parts)
	}
	return e, nil
}

// matches takes a path relative to the input folder.
func (e excluder) matches(rel string) bool {
	if len(e) == 0 {
		return false
	}
	name := strings.Split(strings.ToLower(filepath.ToSlash(rel)), "/")
	for _, pattern := range e {
		if matchPath(pattern, name) {
			return true
		}
	}
	return false
}

// matchPath compares folder by folder. After a mismatch only the last ** takes one
// folder more, which is enough, and keeps patterns with many ** fast.
func matchPath(pattern, name []string) bool {
	p, n := 0, 0
	star, taken := -1, 0 // the last **, and where the folders behind it start
	for n < len(name) {
		if p < len(pattern) && pattern[p] == "**" {
			star, taken = p, n
			p++
			continue
		}
		if p < len(pattern) {
			if ok, _ := path.Match(pattern[p], name[n]); ok { // newExcluder checked for errors
				p++
				n++
				continue
			}
		}
		if star < 0 {
			return false
		}
		taken++
		p, n = star+1, taken
	}
	for p < len(pattern) && pattern[p] == "**" {
		p++
	}
	return p == len(pattern)
}
