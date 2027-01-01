package cgroup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type v2 struct{ dir string }

func (g v2) create(limits Limits) error {
	if err := os.MkdirAll(g.dir, 0o755); err != nil {
		return err
	}
	// A controller works in a group only after every group above it passes it on.
	for _, dir := range []string{mountPoint, filepath.Dir(g.dir)} {
		for controller, needed := range map[string]bool{"cpu": limits.CPUs > 0, "memory": limits.Memory > 0, "pids": limits.Pids > 0} {
			if err := write(dir, "cgroup.subtree_control", "+"+controller); err != nil && needed {
				return fmt.Errorf("enable the %s controller: %w", controller, err)
			}
		}
	}
	if limits.Memory > 0 {
		if err := write(g.dir, "memory.max", strconv.FormatInt(limits.Memory, 10)); err != nil {
			return err
		}
		// Without this, a container could spill over into swap.
		if err := writeOptional(g.dir, "memory.swap.max", "0"); err != nil {
			return err
		}
	}
	if limits.CPUs > 0 {
		if err := write(g.dir, "cpu.max", fmt.Sprintf("%d %d", quota(limits.CPUs), cpuPeriod)); err != nil {
			return err
		}
	}
	return nil
}

func (g v2) LimitPids(limit int64) error {
	return write(g.dir, "pids.max", strconv.FormatInt(limit, 10))
}

func (g v2) Add(pid int) error { return write(g.dir, "cgroup.procs", strconv.Itoa(pid)) }
func (g v2) Delete() error     { return remove(g.dir) }

func (g v2) OOMKills() int64 {
	n, _ := readKey(g.dir, "memory.events", "oom_kill")
	return n
}

func (g v2) Stats() (Stats, error) {
	memory, err1 := readInt(g.dir, "memory.current")
	cache, err2 := readKey(g.dir, "memory.stat", "inactive_file")
	limit, err3 := readInt(g.dir, "memory.max")
	cpu, err4 := readKey(g.dir, "cpu.stat", "usage_usec")
	pids, err5 := readInt(g.dir, "pids.current")
	return Stats{
		// The kernel can drop this cache at any time, so it is not real usage.
		Memory:      max(memory-cache, 0),
		MemoryLimit: limit,
		CPU:         time.Duration(cpu) * time.Microsecond,
		Pids:        pids,
	}, errors.Join(err1, err2, err3, err4, err5)
}
