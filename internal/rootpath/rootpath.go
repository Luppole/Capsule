// Package rootpath resolves paths inside a container's filesystem from outside it.
package rootpath

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const maxLinks = 255

// Resolve returns the host path of name inside root. It follows symbolic links
// the way the container would, so a link to /etc leads to root/etc and not to
// the host's /etc. Parts of the path may be missing.
//
// The result is only safe to use while nothing else can change root, which
// holds before the container's process starts.
func Resolve(root, name string) (string, error) {
	resolved := "/"
	remaining := strings.Split(name, "/")
	for links := 0; len(remaining) > 0; {
		part := remaining[0]
		remaining = remaining[1:]
		// Join cleans the result, so ".." stops at "/".
		next := path.Join(resolved, part)
		if part == ".." || next == resolved {
			resolved = next
			continue
		}
		info, err := os.Lstat(filepath.Join(root, next))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			resolved = next
			continue
		}
		if links++; links > maxLinks {
			return "", &fs.PathError{Op: "resolve", Path: name, Err: errors.New("too many symbolic links")}
		}
		target, err := os.Readlink(filepath.Join(root, next))
		if err != nil {
			return "", err
		}
		if path.IsAbs(target) {
			resolved = "/"
		}
		remaining = append(strings.Split(target, "/"), remaining...)
	}
	return filepath.Join(root, resolved), nil
}
