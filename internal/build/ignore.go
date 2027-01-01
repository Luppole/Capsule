package build

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// ignoreRule is one line of a .dockerignore file.
type ignoreRule struct {
	pattern *regexp.Regexp
	keep    bool // The line started with "!".
}

type ignoreList []ignoreRule

func readIgnore(contextDir string) (ignoreList, error) {
	data, err := os.ReadFile(filepath.Join(contextDir, ".dockerignore"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseIgnore(string(data))
}

func parseIgnore(text string) (ignoreList, error) {
	var list ignoreList
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pattern, keep := strings.CutPrefix(line, "!")
		pattern = strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(pattern)), "/")
		re, err := globToRegexp(pattern)
		if err != nil {
			return nil, err
		}
		list = append(list, ignoreRule{re, keep})
	}
	return list, nil
}

// globToRegexp translates a pattern in which "*" stays within one directory
// and "**" crosses any number of them. A match also covers everything below it.
func globToRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; {
		case strings.HasPrefix(glob[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("(?:/.*)?$")
	return regexp.Compile(b.String())
}

// ignores reports whether to leave out a path. The last rule that matches wins.
func (l ignoreList) ignores(name string) bool {
	ignored := false
	for _, rule := range l {
		if rule.pattern.MatchString(name) {
			ignored = !rule.keep
		}
	}
	return ignored
}
