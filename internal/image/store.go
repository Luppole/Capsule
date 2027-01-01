package image

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Luppole/Capsule/internal/lock"
	"github.com/Luppole/Capsule/internal/reference"
)

// ErrNotFound reports that no local image matches a name.
var ErrNotFound = errors.New("no such image")

// Store keeps images under one directory:
//
//	images/index.json   names and the image that each one points to
//	images/<id>.json    one file for each image
//	layers/<id>/        the files of one layer
type Store struct{ root string }

// Tagged is an image together with one of its names.
type Tagged struct {
	Name string
	Image
}

// NewStore opens the store at root and creates it when it does not exist.
func NewStore(root string) (*Store, error) {
	s := &Store{root: root}
	for _, dir := range []string{s.LayersDir(), filepath.Join(root, "images"), filepath.Join(root, "tmp")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// LayersDir is the directory that holds every layer.
func (s *Store) LayersDir() string { return filepath.Join(s.root, "layers") }

// HasLayer reports whether a layer is already in the store.
func (s *Store) HasLayer(id string) bool {
	_, err := os.Stat(filepath.Join(s.LayersDir(), id))
	return err == nil
}

// Hold keeps Prune from deleting layers until release is called. Anything that
// uses a layer before an image or container refers to it must hold the store.
func (s *Store) Hold() (release func(), err error) {
	return lock.Shared(filepath.Join(s.root, "layers.lock"))
}

// TempDir returns a new directory on the same filesystem as the layers.
func (s *Store) TempDir() (string, error) {
	return os.MkdirTemp(filepath.Join(s.root, "tmp"), "layer-")
}

// AddLayer moves a finished directory into the store under the given ID.
func (s *Store) AddLayer(dir, id string) error {
	// The directory becomes the container's "/", so other users must be able to enter it.
	if err := os.Chmod(dir, 0o755); err != nil {
		return err
	}
	err := os.Rename(dir, filepath.Join(s.LayersDir(), id))
	if s.HasLayer(id) {
		// Another process may have finished the same layer first.
		return os.RemoveAll(dir)
	}
	return err
}

// Put saves an image and points each name at it.
func (s *Store) Put(img Image, names ...reference.Reference) error {
	return s.updateIndex(func(index map[string]string) error {
		data, err := json.MarshalIndent(img, "", "  ")
		if err != nil {
			return err
		}
		if err := lock.WriteFile(s.imagePath(img.ID), data); err != nil {
			return err
		}
		for _, name := range names {
			index[name.String()] = img.ID
		}
		return nil
	})
}

// Get finds an image by name, or by a prefix of its ID.
func (s *Store) Get(name string) (Image, error) {
	index, err := s.readIndex()
	if err != nil {
		return Image{}, err
	}
	if ref, err := reference.Parse(name); err == nil {
		if id, ok := index[ref.String()]; ok {
			return s.load(id)
		}
	}
	id, err := s.matchID(name)
	if err != nil {
		return Image{}, err
	}
	return s.load(id)
}

// List returns every name in the store, sorted.
func (s *Store) List() ([]Tagged, error) {
	index, err := s.readIndex()
	if err != nil {
		return nil, err
	}
	var images []Tagged
	for name, id := range index {
		img, err := s.load(id)
		if err != nil {
			return nil, err
		}
		if ref, err := reference.Parse(name); err == nil {
			name = ref.Familiar()
		}
		images = append(images, Tagged{Name: name, Image: img})
	}
	slices.SortFunc(images, func(a, b Tagged) int { return strings.Compare(a.Name, b.Name) })
	return images, nil
}

// Remove deletes a name, or every name of the image when given an ID.
func (s *Store) Remove(name string) error {
	return s.updateIndex(func(index map[string]string) error {
		if ref, err := reference.Parse(name); err == nil {
			if _, ok := index[ref.String()]; ok {
				delete(index, ref.String())
				return nil
			}
		}
		id, err := s.matchID(name)
		if err != nil {
			return err
		}
		for tag, target := range index {
			if target == id {
				delete(index, tag)
			}
		}
		return nil
	})
}

// Prune deletes images with no name, and layers that nothing uses. The inUse
// function returns the layers that containers need.
func (s *Store) Prune(inUse func() ([]string, error)) error {
	release, err := lock.Exclusive(filepath.Join(s.root, "layers.lock"))
	if err != nil {
		return err
	}
	defer release()

	keep := map[string]bool{}
	layers, err := inUse()
	if err != nil {
		return err
	}
	for _, id := range layers {
		keep[id] = true
	}
	err = s.updateIndex(func(index map[string]string) error {
		named := map[string]bool{}
		for _, id := range index {
			named[id] = true
		}
		ids, err := s.imageIDs()
		if err != nil {
			return err
		}
		for _, id := range ids {
			if !named[id] {
				if err := os.Remove(s.imagePath(id)); err != nil {
					return err
				}
				continue
			}
			img, err := s.load(id)
			if err != nil {
				return err
			}
			for _, layer := range img.Layers {
				keep[layer] = true
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	entries, err := os.ReadDir(s.LayersDir())
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !keep[entry.Name()] {
			if err := os.RemoveAll(filepath.Join(s.LayersDir(), entry.Name())); err != nil {
				return err
			}
		}
	}
	// Nothing is being written while the lock is held, so these are leftovers.
	tmp := filepath.Join(s.root, "tmp")
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	return os.MkdirAll(tmp, 0o700)
}

func (s *Store) imagePath(id string) string { return filepath.Join(s.root, "images", id+".json") }
func (s *Store) indexPath() string          { return filepath.Join(s.root, "images", "index.json") }

func (s *Store) load(id string) (Image, error) {
	data, err := os.ReadFile(s.imagePath(id))
	if err != nil {
		return Image{}, err
	}
	var img Image
	if err := json.Unmarshal(data, &img); err != nil {
		return Image{}, fmt.Errorf("read image %s: %w", id, err)
	}
	return img, nil
}

func (s *Store) imageIDs() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root, "images"))
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		if id, ok := strings.CutSuffix(entry.Name(), ".json"); ok && id != "index" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (s *Store) matchID(prefix string) (string, error) {
	prefix = strings.TrimPrefix(prefix, "sha256:")
	ids, err := s.imageIDs()
	if err != nil {
		return "", err
	}
	match := ""
	for _, id := range ids {
		if len(prefix) < 4 || !strings.HasPrefix(id, prefix) {
			continue
		}
		if match != "" {
			return "", fmt.Errorf("image ID %q is ambiguous", prefix)
		}
		match = id
	}
	if match == "" {
		return "", fmt.Errorf("%w: %s", ErrNotFound, prefix)
	}
	return match, nil
}

func (s *Store) readIndex() (map[string]string, error) {
	index := map[string]string{}
	data, err := os.ReadFile(s.indexPath())
	if errors.Is(err, fs.ErrNotExist) {
		return index, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("read image index: %w", err)
	}
	return index, nil
}

func (s *Store) updateIndex(change func(map[string]string) error) error {
	release, err := lock.Exclusive(filepath.Join(s.root, "images.lock"))
	if err != nil {
		return err
	}
	defer release()
	index, err := s.readIndex()
	if err != nil {
		return err
	}
	if err := change(index); err != nil {
		return err
	}
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	return lock.WriteFile(s.indexPath(), data)
}
