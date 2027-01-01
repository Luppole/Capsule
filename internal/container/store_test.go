package container

import (
	"errors"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func add(t *testing.T, s *Store, name string) *Container {
	t.Helper()
	c := &Container{Name: name, Created: time.Now()}
	if err := s.Add(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGetByNameAndID(t *testing.T) {
	s := newStore(t)
	web := add(t, s, "web")
	add(t, s, "")
	for _, name := range []string{"web", web.ID, web.ShortID(), web.ID[:8]} {
		got, err := s.Get(name)
		if err != nil || got.ID != web.ID || got.State.Status != Created {
			t.Errorf("Get(%q) = %+v, %v", name, got, err)
		}
	}
	for _, name := range []string{"", "nothing"} {
		if _, err := s.Get(name); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q): %v, want ErrNotFound", name, err)
		}
	}
}

func TestNamesAreUniqueAndValid(t *testing.T) {
	s := newStore(t)
	add(t, s, "web")
	for _, name := range []string{"web", "../escape", "-flag", "has space"} {
		if err := s.Add(&Container{Name: name}); err == nil {
			t.Errorf("Add accepted the name %q", name)
		}
	}
}

func TestRemove(t *testing.T) {
	s := newStore(t)
	c := add(t, s, "web")
	if err := s.Remove(c.ID); err != nil {
		t.Fatal(err)
	}
	if all, err := s.List(); err != nil || len(all) != 0 {
		t.Errorf("List = %v, %v", all, err)
	}
	add(t, s, "web")
}

func TestClaimDetectsDeadManager(t *testing.T) {
	s := newStore(t)
	c := add(t, s, "web")
	release, err := s.Claim(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetState(c.ID, State{Status: Running, PID: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(c.ID); err == nil {
		t.Error("a second claim succeeded")
	}
	if got, _ := s.Get("web"); got.State.Status != Running {
		t.Errorf("status with a manager = %s", got.State.Status)
	}
	release()
	if got, _ := s.Get("web"); got.State.Status != Exited || got.State.ExitCode != 137 {
		t.Errorf("state without a manager = %+v", got.State)
	}
}
