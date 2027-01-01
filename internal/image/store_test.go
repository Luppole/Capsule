package image

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Luppole/Capsule/internal/reference"
)

type quiet struct{}

func (quiet) Update(string, int64, int64) {}
func (quiet) Finish(string, string)       {}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func parse(t *testing.T, name string) reference.Reference {
	t.Helper()
	ref, err := reference.Parse(name)
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

// serveImage runs a registry with one single-layer image. When corrupt is set,
// the layer's bytes do not match the digests that describe them.
func serveImage(t *testing.T, corrupt bool) reference.Reference {
	t.Helper()
	layerTar := func(content string) []byte {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		_ = w.WriteHeader(&tar.Header{Name: "hello", Mode: 0o644, Size: int64(len(content)), Uid: os.Getuid(), Gid: os.Getgid()})
		_, _ = w.Write([]byte(content))
		_ = w.Close()
		return buf.Bytes()
	}
	compress := func(b []byte) []byte {
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		_, _ = w.Write(b)
		_ = w.Close()
		return buf.Bytes()
	}
	plain := layerTar("world")
	packed := compress(plain)
	config, _ := json.Marshal(map[string]any{
		"config": map[string]any{"Cmd": []string{"/hello"}},
		"rootfs": map[string]any{"diff_ids": []string{digest(plain)}},
	})
	manifest, _ := json.Marshal(map[string]any{
		"config": map[string]any{"digest": digest(config)},
		"layers": []any{map[string]any{"digest": digest(packed), "size": len(packed)}},
	})
	served := packed
	if corrupt {
		served = compress(layerTar("wrong"))
	}
	content := map[string][]byte{
		"/v2/app/manifests/latest":        manifest,
		"/v2/app/blobs/" + digest(config): config,
		"/v2/app/blobs/" + digest(packed): served,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := content[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return parse(t, strings.TrimPrefix(server.URL, "http://")+"/app")
}

func TestPull(t *testing.T) {
	s, ref := newStore(t), serveImage(t, false)
	img, err := s.Pull(t.Context(), ref, quiet{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(s.LayersDir(), img.Layers[0], "hello"))
	if err != nil || string(got) != "world" {
		t.Errorf("layer file = %q, %v", got, err)
	}
	for _, name := range []string{ref.String(), img.ShortID()} {
		found, err := s.Get(name)
		if err != nil || found.ID != img.ID || found.Config.Cmd[0] != "/hello" {
			t.Errorf("Get(%q) = %+v, %v", name, found, err)
		}
	}
}

func TestPullRejectsCorruptLayer(t *testing.T) {
	s := newStore(t)
	_, err := s.Pull(t.Context(), serveImage(t, true), quiet{})
	if err == nil || !strings.Contains(err.Error(), "does not match its digest") {
		t.Errorf("err = %v, want a digest error", err)
	}
	if entries, _ := os.ReadDir(s.LayersDir()); len(entries) != 0 {
		t.Errorf("a corrupt layer was stored: %v", entries)
	}
}

func TestRemoveAndPrune(t *testing.T) {
	s := newStore(t)
	for _, id := range []string{"shared", "only-a", "only-b", "container"} {
		dir, err := s.TempDir()
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AddLayer(dir, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Put(Image{ID: "aaaa1111", Layers: []string{"shared", "only-a"}}, parse(t, "a")); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(Image{ID: "bbbb2222", Layers: []string{"shared", "only-b"}}, parse(t, "b")); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove("a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(func() ([]string, error) { return []string{"container"}, nil }); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"shared": true, "only-a": false, "only-b": true, "container": true} {
		if s.HasLayer(id) != want {
			t.Errorf("HasLayer(%q) = %v, want %v", id, !want, want)
		}
	}
	if _, err := s.Get("a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Remove: %v", err)
	}
	if images, _ := s.List(); len(images) != 1 || images[0].Name != "b:latest" {
		t.Errorf("List = %+v", images)
	}
}
