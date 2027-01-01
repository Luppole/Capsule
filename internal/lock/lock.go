// Package lock serialises access to shared state between capsule processes.
//
// There is no daemon, so every command works on the same files directly.
package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// ErrHeld reports that another process holds a lock.
var ErrHeld = errors.New("lock is held by another process")

// Exclusive waits until no other process holds the lock at path, then takes it.
func Exclusive(path string) (release func(), err error) { return acquire(path, unix.LOCK_EX) }

// Shared waits until no process holds the lock exclusively, then joins it.
func Shared(path string) (release func(), err error) { return acquire(path, unix.LOCK_SH) }

// TryExclusive takes the lock at once, or returns ErrHeld.
func TryExclusive(path string) (release func(), err error) {
	release, err = acquire(path, unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil, ErrHeld
	}
	return release, err
}

// acquire does not create missing directories. A lock in a directory that has
// been deleted must fail instead of bringing the directory back.
func acquire(path string, how int) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), how)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	// Closing the file releases the lock.
	return func() { _ = f.Close() }, nil
}

// WriteFile replaces a file in one step, so readers never see half of it.
func WriteFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
