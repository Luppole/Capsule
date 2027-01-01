package build

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/rootpath"
)

// source is a tree that COPY reads from: the build context, or another stage.
type source struct {
	root   string
	ignore ignoreList
}

// match expands a pattern to paths relative to the root.
func (s source) match(pattern string) ([]string, error) {
	// Rooting the pattern first means that ".." cannot leave the tree.
	pattern = strings.TrimPrefix(path.Clean("/"+pattern), "/")
	if pattern == "" {
		return []string{"."}, nil
	}
	matches := []string{"."}
	for part := range strings.SplitSeq(pattern, "/") {
		var next []string
		for _, dir := range matches {
			if !strings.ContainsAny(part, "*?[") {
				next = append(next, path.Join(dir, part))
				continue
			}
			resolved, err := rootpath.Resolve(s.root, dir)
			if err != nil {
				return nil, err
			}
			entries, err := os.ReadDir(resolved)
			if err != nil {
				continue // This is a file, so nothing below it can match.
			}
			for _, entry := range entries {
				ok, err := path.Match(part, entry.Name())
				if err != nil {
					return nil, err
				}
				if ok {
					next = append(next, path.Join(dir, entry.Name()))
				}
			}
		}
		matches = next
	}
	matches = slices.DeleteFunc(matches, func(name string) bool {
		resolved, err := rootpath.Resolve(s.root, name)
		if err != nil {
			return true
		}
		_, err = os.Lstat(resolved)
		return err != nil || s.ignores(name)
	})
	if len(matches) == 0 {
		return nil, fmt.Errorf("%q does not exist, or .dockerignore excludes it", pattern)
	}
	return matches, nil
}

// ignores never excludes the root itself.
func (s source) ignores(name string) bool { return name != "." && s.ignore.ignores(name) }

// walk visits name and everything below it. The visited path is relative to
// name. A link that name itself refers to is followed, and others are not.
func (s source) walk(name string, visit func(rel, full string, info fs.FileInfo) error) error {
	start, err := rootpath.Resolve(s.root, name)
	if err != nil {
		return err
	}
	return filepath.WalkDir(start, func(full string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(start, full)
		if err != nil {
			return err
		}
		// A directory that is ignored may still contain files that are not.
		if s.ignores(path.Join(name, rel)) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		return visit(rel, full, info)
	})
}

// digest identifies the content of the matched files. It leaves out times, so
// a fresh checkout of the same files still uses the cache.
func (s source) digest(names []string) (string, error) {
	h := sha256.New()
	for _, name := range names {
		err := s.walk(name, func(rel, full string, info fs.FileInfo) error {
			_, _ = fmt.Fprintf(h, "%q %q %v\n", name, rel, info.Mode())
			switch {
			case info.Mode()&fs.ModeSymlink != 0:
				target, err := os.Readlink(full)
				_, _ = fmt.Fprintf(h, "%q\n", target)
				return err
			case info.Mode().IsRegular():
				_, _ = fmt.Fprintf(h, "%d\n", info.Size())
				f, err := os.Open(full)
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				_, err = io.Copy(h, f)
				return err
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

type owner struct{ uid, gid int }

// copyInto copies the matched files to a destination inside root. It follows
// Docker's rules: a directory's contents are copied rather than the directory
// itself, and a trailing slash means that the destination is a directory.
func (s source) copyInto(root string, names []string, destination string, as owner) error {
	target, err := rootpath.Resolve(root, destination)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	intoDir := strings.HasSuffix(destination, "/") || (err == nil && info.IsDir())
	if len(names) > 1 && !intoDir {
		return errors.New("the destination must end in / when there are several sources")
	}
	for _, name := range names {
		err := s.walk(name, func(rel, full string, info fs.FileInfo) error {
			to := path.Join(destination, rel)
			if rel == "." && !info.IsDir() && intoDir {
				to = path.Join(destination, path.Base(name))
			}
			return copyEntry(root, to, full, info, as)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func copyEntry(root, name, from string, info fs.FileInfo, as owner) error {
	parent, err := rootpath.Resolve(root, path.Dir(path.Join("/", name)))
	if err != nil {
		return err
	}
	if err := makeDirs(parent, as); err != nil {
		return err
	}
	to := filepath.Join(parent, path.Base(path.Join("/", name)))
	if info.IsDir() {
		// An existing link to a directory stays, and the files go where it leads.
		if to, err = rootpath.Resolve(root, name); err != nil {
			return err
		}
		if existing, err := os.Lstat(to); err == nil {
			if !existing.IsDir() {
				return fmt.Errorf("cannot copy a directory over the file %s", name)
			}
			return nil
		}
		if err := makeDirs(to, as); err != nil {
			return err
		}
		return os.Chmod(to, info.Mode())
	}

	if existing, err := os.Lstat(to); err == nil {
		if existing.IsDir() {
			return fmt.Errorf("cannot copy a file over the directory %s", name)
		}
		if err := os.Remove(to); err != nil {
			return err
		}
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(from)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, to); err != nil {
			return err
		}
		return os.Lchown(to, as.uid, as.gid)
	case info.Mode().IsRegular():
		return copyFile(to, from, info, as)
	case info.Mode()&fs.ModeSocket != 0:
		return nil // A socket means nothing without the program that made it.
	}
	return fmt.Errorf("cannot copy %s, because it is not a file, directory or link", name)
}

func copyFile(to, from string, info fs.FileInfo, as owner) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Chown(as.uid, as.gid); err != nil {
		return err
	}
	if err := out.Chmod(info.Mode()); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

// makeDirs is like os.MkdirAll, but sets the owner of directories it creates.
func makeDirs(dir string, as owner) error {
	if info, err := os.Stat(dir); err == nil {
		if !info.IsDir() {
			return &fs.PathError{Op: "mkdir", Path: dir, Err: unix.ENOTDIR}
		}
		return nil
	}
	if err := makeDirs(filepath.Dir(dir), as); err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	return os.Chown(dir, as.uid, as.gid)
}
