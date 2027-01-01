// Package cgroup limits and measures what a container uses.
//
// It writes to the kernel's control group files directly, and supports both
// version 2 and the older version 1 layout.
package cgroup

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	mountPoint = "/sys/fs/cgroup"
	parentName = "capsule"
	cpuPeriod  = 100_000 // microseconds
)

// Limits caps a container's resources. Zero means no limit.
type Limits struct {
	Memory int64   `json:"memory,omitempty"`
	CPUs   float64 `json:"cpus,omitempty"`
	Pids   int64   `json:"pids,omitempty"`
}

// Stats is a snapshot of a container's usage.
type Stats struct {
	Memory      int64
	MemoryLimit int64
	CPU         time.Duration
	Pids        int64
}

// Group is the control group of one container.
type Group interface {
	// Add moves a process into the group. Its future children follow.
	Add(pid int) error
	// LimitPids sets the process limit. Create leaves this one out, because
	// the threads that set a container up would count towards it.
	LimitPids(limit int64) error
	Stats() (Stats, error)
	// OOMKills counts processes that were killed for exceeding the memory limit.
	OOMKills() int64
	Delete() error
}

// IsV2 reports whether the system uses the unified hierarchy.
func IsV2() bool {
	var st unix.Statfs_t
	return unix.Statfs(mountPoint, &st) == nil && st.Type == unix.CGROUP2_SUPER_MAGIC
}

// Open returns the group of an existing container.
func Open(id string) Group {
	if IsV2() {
		return v2{dir: filepath.Join(mountPoint, parentName, id)}
	}
	return v1{name: filepath.Join(parentName, id)}
}

// Create makes a group for a container and applies all limits but Pids.
func Create(id string, limits Limits) (Group, error) {
	var err error
	g := Open(id)
	switch g := g.(type) {
	case v2:
		err = g.create(limits)
	case v1:
		err = g.create(limits)
	}
	if err != nil {
		_ = g.Delete()
		return nil, fmt.Errorf("set resource limits: %w", err)
	}
	return g, nil
}

func write(dir, file, value string) error {
	return os.WriteFile(filepath.Join(dir, file), []byte(value), 0)
}

// writeOptional ignores a file that this kernel does not have, such as the
// swap limit on a kernel without swap accounting.
func writeOptional(dir, file, value string) error {
	if err := write(dir, file, value); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// readInt returns 0 for "max", which is how version 2 writes "no limit".
func readInt(dir, file string) (int64, error) {
	data, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return 0, err
	}
	text := strings.TrimSpace(string(data))
	if text == "max" {
		return 0, nil
	}
	return strconv.ParseInt(text, 10, 64)
}

// readKey finds a value in a file of "name value" lines.
func readKey(dir, file, key string) (int64, error) {
	f, err := os.Open(filepath.Join(dir, file))
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if name, value, ok := strings.Cut(scanner.Text(), " "); ok && name == key {
			return strconv.ParseInt(value, 10, 64)
		}
	}
	return 0, scanner.Err()
}

// remove deletes a group's directory. The kernel refuses while it still
// accounts for processes that have just exited, so this retries briefly.
func remove(dir string) error {
	for range 50 {
		err := unix.Rmdir(dir)
		if err == nil || errors.Is(err, unix.ENOENT) {
			return nil
		}
		if !errors.Is(err, unix.EBUSY) {
			return &fs.PathError{Op: "remove", Path: dir, Err: err}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return &fs.PathError{Op: "remove", Path: dir, Err: unix.EBUSY}
}

func quota(cpus float64) int64 {
	// The kernel rejects a quota below one millisecond.
	return max(int64(cpus*cpuPeriod), 1000)
}
