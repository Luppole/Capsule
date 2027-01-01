package build

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// tree creates files from a map. A value that starts with "->" is a link.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		if target, ok := strings.CutPrefix(content, "->"); ok {
			err = os.Symlink(target, full)
		} else {
			err = os.WriteFile(full, []byte(content), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func list(t *testing.T, root string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			rel, _ := filepath.Rel(root, name)
			names = append(names, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestIgnore(t *testing.T) {
	rules, err := parseIgnore("# comment\nnode_modules\n*.log\n**/*.tmp\ndocs/**\n!docs/keep.md\n")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"main.go": false, "node_modules": true, "node_modules/a/b.js": true, "src/node_modules": false,
		"a.log": true, "src/a.log": false, "a.tmp": true, "src/deep/a.tmp": true,
		"docs/x.md": true, "docs/keep.md": false,
	} {
		if got := rules.ignores(name); got != want {
			t.Errorf("ignores(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestCopyRules(t *testing.T) {
	me := owner{os.Getuid(), os.Getgid()}
	ignore, err := parseIgnore("secret\n")
	if err != nil {
		t.Fatal(err)
	}
	src := source{root: tree(t, map[string]string{
		"a.txt": "a", "b.txt": "b", "dir/c.txt": "c", "dir/sub/d.txt": "d", "secret": "s", "link": "->a.txt",
	}), ignore: ignore}
	tests := []struct {
		pattern, destination string
		want                 []string
	}{
		{"a.txt", "/new.txt", []string{"new.txt"}},
		{"a.txt", "/new/", []string{"new/a.txt"}},
		{"a.txt", "/existing", []string{"existing/a.txt", "existing/file"}},
		{"*.txt", "/t/", []string{"t/a.txt", "t/b.txt"}},
		{"dir", "/d", []string{"d/c.txt", "d/sub/d.txt"}},
		{".", "/all/", []string{"all/a.txt", "all/b.txt", "all/dir/c.txt", "all/dir/sub/d.txt", "all/link"}},
		{"../../dir/c.txt", "/c", []string{"c"}},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+" to "+tt.destination, func(t *testing.T) {
			names, err := src.match(tt.pattern)
			if err != nil {
				t.Fatal(err)
			}
			root := tree(t, map[string]string{"existing/file": ""})
			if err := src.copyInto(root, names, tt.destination, me); err != nil {
				t.Fatal(err)
			}
			got := list(t, root)
			want := tt.want
			if !slices.Contains(want, "existing/file") {
				want = append(slices.Clone(want), "existing/file")
			}
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
	for _, pattern := range []string{"missing", "secret", "*.go"} {
		if names, err := src.match(pattern); err == nil {
			t.Errorf("match(%q) = %v, want an error", pattern, names)
		}
	}
}

func TestCopyStaysInsideRoot(t *testing.T) {
	outside := t.TempDir()
	src := source{root: tree(t, map[string]string{"dir/file": "x"})}
	root := tree(t, map[string]string{"dir": "->" + outside})
	if err := src.copyInto(root, []string{"."}, "/", owner{os.Getuid(), os.Getgid()}); err != nil {
		t.Fatal(err)
	}
	if files := list(t, outside); len(files) != 0 {
		t.Errorf("files were written outside the image: %v", files)
	}
	if _, err := os.Stat(filepath.Join(root, outside, "file")); err != nil {
		t.Errorf("the link was not followed inside the image: %v", err)
	}
}

func TestDigest(t *testing.T) {
	src := source{root: tree(t, map[string]string{"a": "1", "b": "2"})}
	digest := func() string {
		d, err := src.digest([]string{"."})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	before := digest()
	file := filepath.Join(src.root, "a")
	if err := os.Chtimes(file, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if digest() != before {
		t.Error("a new time changed the digest")
	}
	if err := os.WriteFile(file, []byte("3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if digest() == before {
		t.Error("new content did not change the digest")
	}
}
