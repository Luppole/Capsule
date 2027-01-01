package container

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Luppole/Capsule/internal/lock"
)

var (
	// ErrNotFound reports that no container matches a name.
	ErrNotFound = errors.New("no such container")

	namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)
)

// Store keeps one directory for each container:
//
//	config.json   a Container
//	state.json    a State
//	log           everything that the container printed
//	run.lock      held by the process that looks after a running container
//	upper, work   files that the container changed
//	rootfs        where the container's filesystem is mounted
type Store struct{ root string }

// NewStore opens the store in a directory below root.
func NewStore(root string) (*Store, error) {
	s := &Store{root: filepath.Join(root, "containers")}
	return s, os.MkdirAll(s.root, 0o700)
}

// Path returns the location of a container's file.
func (s *Store) Path(id, file string) string { return filepath.Join(s.root, id, file) }

// Add gives a container its ID, and a name if it has none, and saves it.
func (s *Store) Add(c *Container) error {
	release, err := s.lock()
	if err != nil {
		return err
	}
	defer release()

	random := make([]byte, 16)
	_, _ = rand.Read(random) // This never fails.
	c.ID = hex.EncodeToString(random)
	existing, err := s.names()
	if err != nil {
		return err
	}
	if c.Name == "" {
		c.Name = randomName(func(name string) bool { _, taken := existing[name]; return taken })
	}
	if !namePattern.MatchString(c.Name) {
		return fmt.Errorf("invalid container name %q. Use letters, digits, \"_\", \".\" and \"-\"", c.Name)
	}
	if id, taken := existing[c.Name]; taken {
		return fmt.Errorf("the name %q is already used by container %s", c.Name, id[:12])
	}
	if c.Hostname == "" {
		c.Hostname = c.ShortID()
	}
	if err := os.Mkdir(filepath.Join(s.root, c.ID), 0o700); err != nil {
		return err
	}
	if err := s.write(c.ID, "state.json", State{Status: Created}); err != nil {
		return err
	}
	return s.write(c.ID, "config.json", c)
}

// SetState saves a container's state.
func (s *Store) SetState(id string, state State) error { return s.write(id, "state.json", state) }

// Get finds a container by name, by ID, or by the start of its ID.
func (s *Store) Get(name string) (Info, error) {
	names, err := s.names()
	if err != nil {
		return Info{}, err
	}
	if id, ok := names[name]; ok {
		return s.load(id)
	}
	match := ""
	for _, id := range names {
		if name == "" || !strings.HasPrefix(id, name) {
			continue
		}
		if match != "" {
			return Info{}, fmt.Errorf("container ID %q is ambiguous", name)
		}
		match = id
	}
	if match == "" {
		return Info{}, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return s.load(match)
}

// List returns all containers, newest first.
func (s *Store) List() ([]Info, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	var all []Info
	for _, id := range ids {
		info, err := s.load(id)
		if errors.Is(err, fs.ErrNotExist) {
			continue // Another command has just removed it.
		}
		if err != nil {
			return nil, err
		}
		all = append(all, info)
	}
	slices.SortFunc(all, func(a, b Info) int { return b.Created.Compare(a.Created) })
	return all, nil
}

// Claim marks the caller as the one process that runs the container. It fails
// if another process already does. The kernel ends the claim if the caller dies.
func (s *Store) Claim(id string) (release func(), err error) {
	release, err = lock.TryExclusive(s.Path(id, "run.lock"))
	if errors.Is(err, lock.ErrHeld) {
		return nil, errors.New("the container is already running")
	}
	return release, err
}

// Remove deletes a container and its files. The caller must hold its claim.
func (s *Store) Remove(id string) error {
	// Without its configuration a container no longer exists, so a crash
	// halfway through cannot leave a broken one behind.
	if err := os.Remove(s.Path(id, "config.json")); err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(s.root, id))
}

// Layers returns the image layers that containers use.
func (s *Store) Layers() ([]string, error) {
	all, err := s.List()
	var layers []string
	for _, c := range all {
		layers = append(layers, c.Layers...)
	}
	return layers, err
}

func (s *Store) lock() (func(), error) { return lock.Exclusive(filepath.Join(s.root, ".lock")) }

func (s *Store) ids() ([]string, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		if entry.IsDir() {
			ids = append(ids, entry.Name())
		}
	}
	return ids, nil
}

// names maps each container's name to its ID.
func (s *Store) names() (map[string]string, error) {
	ids, err := s.ids()
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, id := range ids {
		var c Container
		if err := s.read(id, "config.json", &c); err == nil {
			names[c.Name] = id
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return names, nil
}

func (s *Store) load(id string) (Info, error) {
	var info Info
	if err := s.read(id, "config.json", &info.Container); err != nil {
		return Info{}, err
	}
	if err := s.read(id, "state.json", &info.State); err != nil {
		return Info{}, err
	}
	if info.State.Status == Running {
		// If nobody holds the claim, the process that ran the container was
		// killed, or the machine restarted. The container died with it.
		release, err := lock.TryExclusive(s.Path(id, "run.lock"))
		if err == nil {
			release()
			// The container may also have finished normally since the first read.
			if err := s.read(id, "state.json", &info.State); err != nil {
				return Info{}, err
			}
			if info.State.Status == Running {
				info.State = State{
					Status: Exited, ExitCode: 137, StartedAt: info.State.StartedAt,
					Error: "the process that managed this container was stopped",
				}
			}
		}
	}
	return info, nil
}

func (s *Store) read(id, file string, v any) error {
	data, err := os.ReadFile(s.Path(id, file))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("read %s of container %s: %w", file, id, err)
	}
	return nil
}

func (s *Store) write(id, file string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return lock.WriteFile(s.Path(id, file), data)
}
