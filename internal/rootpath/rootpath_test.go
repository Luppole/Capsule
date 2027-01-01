package rootpath

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolve(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "usr/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"bin": "usr/bin", "host": "/etc", "climb": "../../../../etc", "chain": "/bin/tool", "loop": "loop",
	} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	for in, want := range map[string]string{
		"/":               "",
		"/usr/bin/sh":     "usr/bin/sh",
		"/bin/sh":         "usr/bin/sh",
		"/host/passwd":    "etc/passwd",
		"/climb/passwd":   "etc/passwd",
		"/chain":          "usr/bin/tool",
		"../../etc":       "etc",
		"/missing/../bin": "usr/bin",
		"relative/path":   "relative/path",
	} {
		got, err := Resolve(root, in)
		if err != nil {
			t.Errorf("Resolve(%q): %v", in, err)
		} else if got != filepath.Join(root, want) {
			t.Errorf("Resolve(%q) = %q, want %q", in, got, filepath.Join(root, want))
		}
	}
	if _, err := Resolve(root, "/loop"); err == nil {
		t.Error("a link that points to itself should fail")
	}
}
