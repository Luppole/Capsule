package layer

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func archive(t *testing.T, entries ...tar.Header) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, hdr := range entries {
		body := []byte(nil)
		if hdr.Typeflag == tar.TypeReg {
			body = []byte("content of " + hdr.Name)
			hdr.Size = int64(len(body))
		}
		if hdr.Mode == 0 {
			hdr.Mode = 0o755
		}
		hdr.Uid, hdr.Gid = os.Getuid(), os.Getgid()
		if err := w.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestExtract(t *testing.T) {
	dir := t.TempDir()
	when := time.Unix(1_000_000_000, 0)
	buf := archive(t,
		tar.Header{Name: "bin/", Typeflag: tar.TypeDir, ModTime: when},
		tar.Header{Name: "./bin/su", Typeflag: tar.TypeReg, Mode: 0o4755},
		tar.Header{Name: "bin/sh", Typeflag: tar.TypeSymlink, Linkname: "/bin/su"},
		tar.Header{Name: "bin/hard", Typeflag: tar.TypeLink, Linkname: "bin/su"},
		tar.Header{Name: "deep/without/parents", Typeflag: tar.TypeReg},
	)
	size, err := Extract(buf, dir)
	if err != nil {
		t.Fatal(err)
	}
	if size == 0 {
		t.Error("size = 0")
	}
	info, err := os.Stat(filepath.Join(dir, "bin/su"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSetuid == 0 || info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, want setuid and 0755", info.Mode())
	}
	hard, err := os.Stat(filepath.Join(dir, "bin/hard"))
	if err != nil || !os.SameFile(info, hard) {
		t.Errorf("bin/hard is not a hard link to bin/su (%v)", err)
	}
	if link, _ := os.Readlink(filepath.Join(dir, "bin/sh")); link != "/bin/su" {
		t.Errorf("link = %q", link)
	}
	if bin, _ := os.Stat(filepath.Join(dir, "bin")); !bin.ModTime().Equal(when) {
		t.Errorf("directory time = %v, want %v", bin.ModTime(), when)
	}
}

func TestExtractStaysInsideDirectory(t *testing.T) {
	outside := t.TempDir()
	tests := map[string][]tar.Header{
		"parent path": {{Name: "../../escape", Typeflag: tar.TypeReg}},
		"absolute symlink": {
			{Name: "link", Typeflag: tar.TypeSymlink, Linkname: outside},
			{Name: "link/escape", Typeflag: tar.TypeReg},
		},
		"hard link": {{Name: "passwd", Typeflag: tar.TypeLink, Linkname: "../../../../etc/passwd"}},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "a", "b")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			_, err := Extract(archive(t, entries...), dir)
			if name != "parent path" && err == nil {
				t.Error("want an error")
			}
			for _, p := range []string{filepath.Join(outside, "escape"), filepath.Join(parent, "escape")} {
				if _, err := os.Lstat(p); err == nil {
					t.Errorf("%s was written outside the layer", p)
				}
			}
		})
	}
}

func TestExtractConvertsWhiteouts(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("device nodes need root")
	}
	dir := t.TempDir()
	_, err := Extract(archive(t,
		tar.Header{Name: "etc/.wh.motd", Typeflag: tar.TypeReg},
		tar.Header{Name: "var/.wh..wh..opq", Typeflag: tar.TypeReg},
	), dir)
	if err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Join(dir, "etc/motd"), &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFCHR || st.Rdev != 0 {
		t.Errorf("whiteout has mode %o and device %d", st.Mode, st.Rdev)
	}
	value := make([]byte, 8)
	n, err := unix.Lgetxattr(filepath.Join(dir, "var"), "trusted.overlay.opaque", value)
	if err != nil || string(value[:n]) != "y" {
		t.Errorf("opaque marker = %q, %v", value[:max(n, 0)], err)
	}
}
