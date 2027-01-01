// Package layer unpacks image layers into directories that overlayfs can stack.
package layer

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	whiteoutPrefix = ".wh."
	opaqueMarker   = ".wh..wh..opq"
	xattrPrefix    = "SCHILY.xattr."
)

// Extract unpacks a layer's tar stream into dir and returns the bytes written.
//
// Layers come from the internet, so every path goes through os.Root, which
// refuses to follow ".." or a symbolic link out of dir. Deletions, which image
// layers record as ".wh." files, become the markers that overlayfs expects.
func Extract(r io.Reader, dir string) (int64, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()

	e := extractor{root: root, chown: os.Geteuid() == 0, dirTimes: map[string]time.Time{}}
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return e.size, fmt.Errorf("read layer: %w", err)
		}
		if err := e.entry(hdr, tr); err != nil {
			return e.size, fmt.Errorf("extract %s: %w", hdr.Name, err)
		}
	}
	// Writing into a directory changes its time, so directories come last.
	for name, t := range e.dirTimes {
		if err := root.Chtimes(name, t, t); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return e.size, err
		}
	}
	return e.size, nil
}

type extractor struct {
	root     *os.Root
	chown    bool
	size     int64
	dirTimes map[string]time.Time
}

func (e *extractor) entry(hdr *tar.Header, content io.Reader) error {
	// Rooting the path first means that no number of ".." can climb above it.
	name := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
	if name == "" {
		name = "."
	}
	parent, base := path.Split(name)
	parent = path.Clean(parent)
	if parent != "." {
		if err := e.root.MkdirAll(parent, 0o755); err != nil {
			return err
		}
	}
	if base == opaqueMarker {
		return e.withDir(parent, func(fd int) error {
			return unix.Fsetxattr(fd, "trusted.overlay.opaque", []byte("y"), 0)
		})
	}
	if deleted, ok := strings.CutPrefix(base, whiteoutPrefix); ok {
		if deleted == "" || deleted == "." || deleted == ".." {
			return errors.New("invalid whiteout")
		}
		if err := e.root.RemoveAll(path.Join(parent, deleted)); err != nil {
			return err
		}
		// A character device numbered 0/0 tells overlayfs that the file is gone.
		return e.withDir(parent, func(fd int) error {
			return unix.Mknodat(fd, deleted, unix.S_IFCHR, 0)
		})
	}
	return e.create(name, parent, base, hdr, content)
}

func (e *extractor) create(name, parent, base string, hdr *tar.Header, content io.Reader) error {
	mode := hdr.FileInfo().Mode()
	existing, err := e.root.Lstat(name)
	if err == nil && (!existing.IsDir() || hdr.Typeflag != tar.TypeDir) {
		if name == "." {
			return errors.New("the layer replaces its own root")
		}
		if err := e.root.RemoveAll(name); err != nil {
			return err
		}
	}

	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := e.root.Mkdir(name, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		e.dirTimes[name] = hdr.ModTime
	case tar.TypeReg:
		if err := e.file(name, hdr, content); err != nil {
			return err
		}
	case tar.TypeSymlink:
		if err := e.root.Symlink(hdr.Linkname, name); err != nil {
			return err
		}
		return e.own(name, hdr)
	case tar.TypeLink:
		target := strings.TrimPrefix(path.Clean("/"+hdr.Linkname), "/")
		return e.root.Link(target, name)
	case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
		kind := map[byte]uint32{tar.TypeChar: unix.S_IFCHR, tar.TypeBlock: unix.S_IFBLK, tar.TypeFifo: unix.S_IFIFO}[hdr.Typeflag]
		dev := unix.Mkdev(uint32(hdr.Devmajor), uint32(hdr.Devminor))
		if err := e.withDir(parent, func(fd int) error {
			return unix.Mknodat(fd, base, kind|uint32(mode.Perm()), int(dev))
		}); err != nil {
			return err
		}
	default:
		return nil
	}

	// chown clears the setuid bit, so the mode has to follow it.
	if err := e.own(name, hdr); err != nil {
		return err
	}
	if err := e.root.Chmod(name, mode); err != nil {
		return err
	}
	return e.root.Chtimes(name, hdr.ModTime, hdr.ModTime)
}

func (e *extractor) file(name string, hdr *tar.Header, content io.Reader) error {
	f, err := e.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	n, err := io.Copy(f, content)
	e.size += n
	if err != nil {
		return err
	}
	if err := e.own(name, hdr); err != nil {
		return err
	}
	// File capabilities are the one extended attribute that programs depend on.
	if value, ok := hdr.PAXRecords[xattrPrefix+"security.capability"]; ok && e.chown {
		if err := unix.Fsetxattr(int(f.Fd()), "security.capability", []byte(value), 0); err != nil {
			return fmt.Errorf("set capabilities: %w", err)
		}
	}
	return f.Close()
}

func (e *extractor) own(name string, hdr *tar.Header) error {
	if !e.chown {
		return nil
	}
	return e.root.Lchown(name, hdr.Uid, hdr.Gid)
}

func (e *extractor) withDir(name string, fn func(fd int) error) error {
	dir, err := e.root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return fn(int(dir.Fd()))
}
