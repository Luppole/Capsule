// Package registry downloads images from any registry that speaks the
// OCI distribution protocol, such as Docker Hub or ghcr.io.
package registry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Luppole/Capsule/internal/reference"
)

// maxDocumentSize bounds manifests and configurations, which are held in memory.
const maxDocumentSize = 8 << 20

var challengeParam = regexp.MustCompile(`([a-zA-Z]+)="([^"]*)"`)

// Client talks to one repository of one registry.
type Client struct {
	http *http.Client
	base string
	repo string

	mu    sync.Mutex
	token string
}

// NewClient returns a client for the repository that ref names.
func NewClient(ref reference.Reference) *Client {
	host, scheme := ref.Registry, "https"
	if host == "docker.io" {
		host = "registry-1.docker.io"
	}
	if isLoopback(host) {
		scheme = "http"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 30 * time.Second
	return &Client{
		http: &http.Client{Transport: transport},
		base: scheme + "://" + host + "/v2/" + ref.Repository,
		repo: ref.Repository,
	}
}

func isLoopback(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

// Manifest fetches the manifest for a tag or digest. If the registry answers
// with a multi-platform index, it follows the entry for this machine.
func (c *Client) Manifest(ctx context.Context, identifier string) (*Manifest, error) {
	body, mediaType, err := c.manifestDocument(ctx, identifier)
	if err != nil {
		return nil, err
	}
	if mediaType == mediaTypeDockerList || mediaType == mediaTypeOCIIndex {
		var idx index
		if err := json.Unmarshal(body, &idx); err != nil {
			return nil, fmt.Errorf("decode image index: %w", err)
		}
		desc, err := selectPlatform(idx.Manifests, runtime.GOARCH)
		if err != nil {
			return nil, err
		}
		if body, _, err = c.manifestDocument(ctx, desc.Digest); err != nil {
			return nil, err
		}
	}
	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	if m.Config.Digest == "" {
		return nil, errors.New("the registry returned a manifest with no configuration")
	}
	return &m, nil
}

func selectPlatform(manifests []Descriptor, arch string) (Descriptor, error) {
	for _, m := range manifests {
		if m.Platform != nil && m.Platform.OS == "linux" && m.Platform.Architecture == arch {
			return m, nil
		}
	}
	return Descriptor{}, fmt.Errorf("image has no version for linux/%s", arch)
}

func (c *Client) manifestDocument(ctx context.Context, identifier string) ([]byte, string, error) {
	accept := strings.Join([]string{mediaTypeOCIIndex, mediaTypeDockerList, mediaTypeOCIManifest, mediaTypeDockerManifest}, ", ")
	resp, err := c.get(ctx, "/manifests/"+identifier, accept)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readDocument(resp.Body)
	if err != nil {
		return nil, "", err
	}
	if strings.HasPrefix(identifier, "sha256:") {
		if err := verify(body, identifier); err != nil {
			return nil, "", err
		}
	}
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	return body, mediaType, nil
}

// Document fetches a small blob, such as an image configuration, and checks its digest.
func (c *Client) Document(ctx context.Context, digest string) ([]byte, error) {
	blob, err := c.Blob(ctx, digest)
	if err != nil {
		return nil, err
	}
	defer func() { _ = blob.Close() }()
	body, err := readDocument(blob)
	if err != nil {
		return nil, err
	}
	return body, verify(body, digest)
}

// Blob opens a blob for reading. The caller must check the digest.
func (c *Client) Blob(ctx context.Context, digest string) (io.ReadCloser, error) {
	resp, err := c.get(ctx, "/blobs/"+digest, "*/*")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func readDocument(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxDocumentSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxDocumentSize {
		return nil, errors.New("the registry sent a document that is too large")
	}
	return body, nil
}

func verify(body []byte, digest string) error {
	sum := sha256.Sum256(body)
	if got := "sha256:" + hex.EncodeToString(sum[:]); got != digest {
		return fmt.Errorf("digest mismatch: got %s, want %s", got, digest)
	}
	return nil
}

func (c *Client) get(ctx context.Context, path, accept string) (*http.Response, error) {
	// The first request finds out how to authenticate, and the second uses the token.
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", accept)
		c.mu.Lock()
		token := c.token
		c.mu.Unlock()
		if token != "" {
			// Go drops this header when a registry redirects to a storage host.
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := c.http.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			if err := c.authenticate(ctx, resp.Header.Get("WWW-Authenticate")); err != nil {
				return nil, err
			}
			continue
		}
		return nil, c.statusError(resp.StatusCode)
	}
}

func (c *Client) statusError(code int) error {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return fmt.Errorf("image %s was not found, or is private", c.repo)
	case http.StatusTooManyRequests:
		return errors.New("the registry's download limit was reached, so try again later")
	default:
		return fmt.Errorf("the registry answered %d %s", code, http.StatusText(code))
	}
}

// authenticate exchanges a WWW-Authenticate challenge for an anonymous token.
func (c *Client) authenticate(ctx context.Context, challenge string) error {
	scheme, rest, _ := strings.Cut(challenge, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return c.statusError(http.StatusUnauthorized)
	}
	params := map[string]string{}
	for _, m := range challengeParam.FindAllStringSubmatch(rest, -1) {
		params[strings.ToLower(m[1])] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Host == "" {
		return errors.New("the registry sent an invalid authentication challenge")
	}
	query := realm.Query()
	query.Set("scope", "repository:"+c.repo+":pull")
	if params["service"] != "" {
		query.Set("service", params["service"])
	}
	realm.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("authenticate: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return c.statusError(resp.StatusCode)
	}
	var answer struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxDocumentSize)).Decode(&answer); err != nil {
		return fmt.Errorf("decode token: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.token = answer.Token
	if c.token == "" {
		c.token = answer.AccessToken
	}
	return nil
}
