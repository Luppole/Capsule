package image

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/Luppole/Capsule/internal/layer"
	"github.com/Luppole/Capsule/internal/reference"
	"github.com/Luppole/Capsule/internal/registry"
)

const (
	parallelDownloads = 3
	downloadAttempts  = 3
)

// Progress receives updates about one layer while Pull runs. Calls for
// different layers can arrive at the same time.
type Progress interface {
	// Update reports the compressed bytes read so far out of total.
	Update(layer string, done, total int64)
	// Finish reports that a layer is complete, such as "Pull complete".
	Finish(layer, status string)
}

// Pull downloads an image for this machine's architecture and stores it.
func (s *Store) Pull(ctx context.Context, ref reference.Reference, progress Progress) (Image, error) {
	release, err := s.Hold()
	if err != nil {
		return Image{}, err
	}
	defer release()

	client := registry.NewClient(ref)
	manifest, err := client.Manifest(ctx, ref.Identifier())
	if err != nil {
		return Image{}, fmt.Errorf("pull %s: %w", ref.Familiar(), err)
	}
	raw, err := client.Document(ctx, manifest.Config.Digest)
	if err != nil {
		return Image{}, fmt.Errorf("pull %s: %w", ref.Familiar(), err)
	}
	var doc document
	if err := json.Unmarshal(raw, &doc); err != nil {
		return Image{}, fmt.Errorf("decode image configuration: %w", err)
	}
	if len(doc.RootFS.DiffIDs) != len(manifest.Layers) {
		return Image{}, errors.New("the image's manifest and configuration list different layers")
	}

	img := Image{ID: strings.TrimPrefix(manifest.Config.Digest, "sha256:"), Config: doc.Config}
	if doc.Created != nil {
		img.Created = *doc.Created
	}
	if err := s.pullLayers(ctx, client, manifest.Layers, doc.RootFS.DiffIDs, progress); err != nil {
		return Image{}, fmt.Errorf("pull %s: %w", ref.Familiar(), err)
	}
	for i, desc := range manifest.Layers {
		img.Layers = append(img.Layers, LayerID(doc.RootFS.DiffIDs[i]))
		img.Size += desc.Size
	}
	return img, s.Put(img, ref)
}

// LayerID turns a digest into a directory name. It is shortened because the
// kernel limits a mount's options, which list every layer, to one page.
func LayerID(digest string) string {
	digest = strings.TrimPrefix(digest, "sha256:")
	return digest[:min(32, len(digest))]
}

func (s *Store) pullLayers(ctx context.Context, client *registry.Client, layers []registry.Descriptor, diffIDs []string, progress Progress) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	slots := make(chan struct{}, parallelDownloads)
	started := map[string]bool{}
	for i, desc := range layers {
		diffID := diffIDs[i]
		if !validDigest(diffID) || !validDigest(desc.Digest) {
			cancel(errors.New("the image lists an invalid layer digest"))
			break
		}
		name := strings.TrimPrefix(desc.Digest, "sha256:")[:12]
		if started[diffID] {
			continue
		}
		started[diffID] = true
		if s.HasLayer(LayerID(diffID)) {
			progress.Finish(name, "Already exists")
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			var err error
			for range downloadAttempts {
				if err = s.pullLayer(ctx, client, desc, diffID, name, progress); err == nil || ctx.Err() != nil {
					break
				}
			}
			if err != nil {
				cancel(fmt.Errorf("layer %s: %w", name, err))
				return
			}
			progress.Finish(name, "Pull complete")
		})
	}
	wg.Wait()
	return context.Cause(ctx)
}

func validDigest(digest string) bool {
	sum, ok := strings.CutPrefix(digest, "sha256:")
	decoded, err := hex.DecodeString(sum)
	return ok && err == nil && len(decoded) == sha256.Size
}

// pullLayer unpacks a layer while it downloads. It adds the layer to the store
// only after both digests match: the compressed one from the manifest, and the
// uncompressed one from the image configuration.
func (s *Store) pullLayer(ctx context.Context, client *registry.Client, desc registry.Descriptor, diffID, name string, progress Progress) error {
	blob, err := client.Blob(ctx, desc.Digest)
	if err != nil {
		return err
	}
	defer func() { _ = blob.Close() }()

	compressed, uncompressed := sha256.New(), sha256.New()
	counter := &countingReader{r: io.TeeReader(blob, compressed), update: func(n int64) { progress.Update(name, n, desc.Size) }}
	buffered := bufio.NewReader(counter)
	stream, err := decompress(buffered)
	if err != nil {
		return err
	}
	stream = io.TeeReader(stream, uncompressed)

	dir, err := s.TempDir()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if _, err := layer.Extract(stream, dir); err != nil {
		return err
	}
	// Archives can end in padding, which the digests cover too.
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return err
	}
	if _, err := io.Copy(io.Discard, buffered); err != nil {
		return err
	}
	if "sha256:"+hex.EncodeToString(compressed.Sum(nil)) != desc.Digest ||
		"sha256:"+hex.EncodeToString(uncompressed.Sum(nil)) != diffID {
		return errors.New("the download does not match its digest")
	}
	return s.AddLayer(dir, LayerID(diffID))
}

func decompress(r *bufio.Reader) (io.Reader, error) {
	magic, err := r.Peek(4)
	if err != nil {
		return nil, fmt.Errorf("read layer: %w", err)
	}
	switch {
	case magic[0] == 0x1f && magic[1] == 0x8b:
		return gzip.NewReader(r)
	case string(magic) == "\x28\xb5\x2f\xfd":
		return nil, errors.New("zstd compression is not supported")
	}
	return r, nil
}

type countingReader struct {
	r      io.Reader
	n      int64
	update func(int64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	c.update(c.n)
	return n, err
}
