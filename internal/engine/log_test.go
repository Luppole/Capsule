package engine

import (
	"bytes"
	"testing"
	"time"

	"github.com/Luppole/Capsule/internal/container"
)

func TestLogs(t *testing.T) {
	e, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := container.Container{Name: "web", Created: time.Now()}
	if err := e.Containers.Add(&c); err != nil {
		t.Fatal(err)
	}
	log, err := openLog(e.Containers.Path(c.ID, "log"))
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := log.stream("stdout"), log.stream("stderr")
	for _, chunk := range []string{"one\ntw", "o\nthree\n", "no newline"} {
		if _, err := stdout.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := stderr.Write([]byte("problem\n")); err != nil {
		t.Fatal(err)
	}
	stdout.flush()
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		tail             int
		wantOut, wantErr string
	}{
		{-1, "one\ntwo\nthree\nno newline", "problem\n"},
		{2, "no newline", "problem\n"},
		{0, "", ""},
	}
	for _, tt := range tests {
		var out, errOut bytes.Buffer
		if err := e.Logs(t.Context(), "web", LogOptions{Tail: tt.tail}, &out, &errOut); err != nil {
			t.Fatal(err)
		}
		if out.String() != tt.wantOut || errOut.String() != tt.wantErr {
			t.Errorf("tail %d: stdout %q, stderr %q", tt.tail, out.String(), errOut.String())
		}
	}
}
