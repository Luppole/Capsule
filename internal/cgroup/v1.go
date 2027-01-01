package cgroup

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// v1 has a separate tree for each controller, so one group is many directories.
type v1 struct{ name string }

var v1Controllers = []string{"cpu", "cpuacct", "memory", "pids"}

// v1Unlimited is above any real limit. Version 1 reports "no limit" as the
// largest multiple of the page size.
const v1Unlimited = 1 << 60

func (g v1) dir(controller string) string {
	return filepath.Join(mountPoint, controller, g.name)
}

func (g v1) create(limits Limits) error {
	for _, controller := range v1Controllers {
		if err := os.MkdirAll(g.dir(controller), 0o755); err != nil {
			return err
		}
	}
	if limits.Memory > 0 {
		value := strconv.FormatInt(limits.Memory, 10)
		if err := write(g.dir("memory"), "memory.limit_in_bytes", value); err != nil {
			return err
		}
		if err := writeOptional(g.dir("memory"), "memory.memsw.limit_in_bytes", value); err != nil {
			return err
		}
	}
	if limits.CPUs > 0 {
		if err := write(g.dir("cpu"), "cpu.cfs_period_us", strconv.Itoa(cpuPeriod)); err != nil {
			return err
		}
		if err := write(g.dir("cpu"), "cpu.cfs_quota_us", strconv.FormatInt(quota(limits.CPUs), 10)); err != nil {
			return err
		}
	}
	return nil
}

func (g v1) LimitPids(limit int64) error {
	return write(g.dir("pids"), "pids.max", strconv.FormatInt(limit, 10))
}

func (g v1) Add(pid int) error {
	for _, controller := range v1Controllers {
		if err := write(g.dir(controller), "cgroup.procs", strconv.Itoa(pid)); err != nil {
			return err
		}
	}
	return nil
}

func (g v1) Delete() error {
	var errs []error
	for _, controller := range v1Controllers {
		errs = append(errs, remove(g.dir(controller)))
	}
	return errors.Join(errs...)
}

func (g v1) OOMKills() int64 {
	n, _ := readKey(g.dir("memory"), "memory.oom_control", "oom_kill")
	return n
}

func (g v1) Stats() (Stats, error) {
	memory, err1 := readInt(g.dir("memory"), "memory.usage_in_bytes")
	cache, err2 := readKey(g.dir("memory"), "memory.stat", "total_inactive_file")
	limit, err3 := readInt(g.dir("memory"), "memory.limit_in_bytes")
	cpu, err4 := readInt(g.dir("cpuacct"), "cpuacct.usage")
	pids, err5 := readInt(g.dir("pids"), "pids.current")
	if limit > v1Unlimited {
		limit = 0
	}
	return Stats{Memory: max(memory-cache, 0), MemoryLimit: limit, CPU: time.Duration(cpu), Pids: pids},
		errors.Join(err1, err2, err3, err4, err5)
}
