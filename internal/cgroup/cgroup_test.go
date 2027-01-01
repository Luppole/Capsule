package cgroup

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestReadValues(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"number": "42\n", "max": "max\n", "keys": "oom 1\noom_kill 3\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := readInt(dir, "number"); n != 42 || err != nil {
		t.Errorf("number = %d, %v", n, err)
	}
	if n, err := readInt(dir, "max"); n != 0 || err != nil {
		t.Errorf("max = %d, %v", n, err)
	}
	if n, err := readKey(dir, "keys", "oom_kill"); n != 3 || err != nil {
		t.Errorf("oom_kill = %d, %v", n, err)
	}
	if err := writeOptional(filepath.Join(dir, "absent"), "file", "1"); err != nil {
		t.Errorf("writeOptional on a missing file: %v", err)
	}
}

func TestQuotaHasMinimum(t *testing.T) {
	if got := quota(1.5); got != 150_000 {
		t.Errorf("quota(1.5) = %d", got)
	}
	if got := quota(0.0001); got != 1000 {
		t.Errorf("quota(0.0001) = %d", got)
	}
}

// TestGroup uses the real kernel interface, on whichever version is running.
func TestGroup(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("control groups need root")
	}
	g, err := Create("unit-test", Limits{Memory: 64 << 20, CPUs: 0.5, Pids: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := g.Delete(); err != nil {
			t.Errorf("Delete: %v", err)
		}
	}()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if err := g.Add(cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if err := g.LimitPids(10); err != nil {
		t.Fatal(err)
	}
	stats, err := g.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.Pids != 1 || stats.MemoryLimit != 64<<20 {
		t.Errorf("stats = %+v", stats)
	}
}
