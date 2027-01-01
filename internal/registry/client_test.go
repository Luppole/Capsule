package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/Luppole/Capsule/internal/reference"
)

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeRegistry serves one multi-platform image and demands a token.
func fakeRegistry(t *testing.T) (*Client, string) {
	t.Helper()
	config := []byte(`{"architecture":"test"}`)
	manifest := mustJSON(t, Manifest{
		MediaType: mediaTypeOCIManifest,
		Config:    Descriptor{Digest: digestOf(config)},
	})
	idx := mustJSON(t, index{Manifests: []Descriptor{
		{Digest: "sha256:wrong", Platform: &Platform{OS: "windows", Architecture: runtime.GOARCH}},
		{Digest: digestOf(manifest), Platform: &Platform{OS: "linux", Architecture: runtime.GOARCH}},
	}})

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("scope"); got != "repository:app:pull" {
			t.Errorf("scope = %q", got)
		}
		_, _ = fmt.Fprint(w, `{"token":"secret"}`)
	})
	serve := func(path, mediaType string, body []byte) {
		mux.HandleFunc("/v2/app"+path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer secret" {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token",service="test"`, server.URL))
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", mediaType)
			_, _ = w.Write(body)
		})
	}
	serve("/manifests/latest", mediaTypeOCIIndex, idx)
	serve("/manifests/"+digestOf(manifest), mediaTypeOCIManifest, manifest)
	serve("/blobs/"+digestOf(config), "application/octet-stream", config)
	serve("/blobs/"+digestOf([]byte("other")), "application/octet-stream", []byte("tampered"))

	ref, err := reference.Parse(strings.TrimPrefix(server.URL, "http://") + "/app")
	if err != nil {
		t.Fatal(err)
	}
	return NewClient(ref), digestOf(config)
}

func TestManifestAuthenticatesAndSelectsPlatform(t *testing.T) {
	client, want := fakeRegistry(t)
	m, err := client.Manifest(t.Context(), "latest")
	if err != nil {
		t.Fatal(err)
	}
	if m.Config.Digest != want {
		t.Errorf("config digest = %s, want %s", m.Config.Digest, want)
	}
	if _, err := client.Document(t.Context(), m.Config.Digest); err != nil {
		t.Errorf("Document: %v", err)
	}
}

func TestDocumentRejectsTamperedContent(t *testing.T) {
	client, _ := fakeRegistry(t)
	if _, err := client.Document(t.Context(), digestOf([]byte("other"))); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Errorf("err = %v, want a digest mismatch", err)
	}
}

func TestMissingImage(t *testing.T) {
	client, _ := fakeRegistry(t)
	if _, err := client.Manifest(t.Context(), "nope"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("err = %v, want not found", err)
	}
}

func TestSelectPlatformReportsMissingArchitecture(t *testing.T) {
	_, err := selectPlatform([]Descriptor{{Platform: &Platform{OS: "linux", Architecture: "s390x"}}}, "amd64")
	if err == nil {
		t.Error("want an error")
	}
}
