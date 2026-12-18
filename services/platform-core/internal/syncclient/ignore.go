package syncclient

import (
	"path"
	"strings"
)

// Ignorer decides which relative paths never take part in sync. Built-in rules cover dot files,
// editor temp files and OS junk; users add gitignore-style globs via config or `.fasteda-ignore`.
//
//	*.log          any basename
//	build/         directory (and everything below it)
//	/docs/draft*   anchored to the sync root (contains a slash)
type Ignorer struct{ rules []ignoreRule }

type ignoreRule struct {
	pat      string
	dirOnly  bool
	anchored bool
}

func NewIgnorer(patterns []string, fileContent string) *Ignorer {
	ig := &Ignorer{}
	add := func(line string) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			return
		}
		r := ignoreRule{}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimRight(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			r.anchored = true
			line = strings.TrimLeft(line, "/")
		} else if strings.Contains(line, "/") {
			r.anchored = true
		}
		if line == "" {
			return
		}
		r.pat = line
		ig.rules = append(ig.rules, r)
	}
	for _, p := range patterns {
		add(p)
	}
	for _, l := range strings.Split(fileContent, "\n") {
		add(l)
	}
	return ig
}

func builtinIgnoredName(name string) bool {
	if name == "" {
		return true
	}
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~$") {
		return true
	}
	l := strings.ToLower(name)
	for _, suf := range []string{".tmp", ".part", ".fasteda-tmp", ".crdownload", ".swp", ".swx"} {
		if strings.HasSuffix(l, suf) {
			return true
		}
	}
	return l == "thumbs.db" || l == "desktop.ini"
}

// Match reports whether rel (slash separated, relative to the sync root) is ignored.
func (ig *Ignorer) Match(rel string, isDir bool) bool {
	if rel == "" {
		return false
	}
	segs := strings.Split(rel, "/")
	cum := ""
	for i, seg := range segs {
		if cum == "" {
			cum = seg
		} else {
			cum += "/" + seg
		}
		if builtinIgnoredName(seg) {
			return true
		}
		segIsDir := i < len(segs)-1 || isDir
		if ig == nil {
			continue
		}
		for _, r := range ig.rules {
			if r.dirOnly && !segIsDir {
				continue
			}
			target := seg
			if r.anchored {
				target = cum
			}
			if ok, _ := path.Match(r.pat, target); ok {
				return true
			}
		}
	}
	return false
}

// pathExcluded implements selective sync: rel is inside (or equal to) an excluded remote folder.
func pathExcluded(rel string, excluded []string) bool {
	for _, p := range excluded {
		p = strings.Trim(p, "/")
		if p == "" {
			continue
		}
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	return false
}
