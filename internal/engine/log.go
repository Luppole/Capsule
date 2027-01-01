package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/Luppole/Capsule/internal/container"
)

const (
	maxLogLine   = 16 << 10
	pollInterval = 100 * time.Millisecond
)

// logEntry is one line of a container's log file.
type logEntry struct {
	Time   time.Time `json:"time"`
	Stream string    `json:"stream"`
	Text   string    `json:"text"`
}

// logFile records output as lines of JSON.
type logFile struct {
	mu sync.Mutex
	f  *os.File
}

func openLog(path string) (*logFile, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	return &logFile{f: f}, err
}

func (l *logFile) Close() error { return l.f.Close() }

func (l *logFile) write(stream string, text []byte) error {
	line, err := json.Marshal(logEntry{Time: time.Now(), Stream: stream, Text: string(text)})
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err = l.f.Write(append(line, '\n'))
	return err
}

// stream returns a writer for "stdout" or "stderr".
func (l *logFile) stream(name string) *logStream { return &logStream{log: l, name: name} }

// logStream collects output until a line is complete.
type logStream struct {
	log     *logFile
	name    string
	pending []byte
}

func (s *logStream) Write(p []byte) (int, error) {
	s.pending = append(s.pending, p...)
	for {
		end := bytes.IndexByte(s.pending, '\n') + 1
		if end == 0 {
			if len(s.pending) < maxLogLine {
				return len(p), nil
			}
			end = len(s.pending)
		}
		if err := s.log.write(s.name, s.pending[:end]); err != nil {
			return 0, err
		}
		s.pending = s.pending[end:]
	}
}

// flush records a last line that has no newline.
func (s *logStream) flush() {
	if len(s.pending) > 0 {
		_ = s.log.write(s.name, s.pending)
		s.pending = nil
	}
}

// LogOptions selects what Logs prints.
type LogOptions struct {
	Follow     bool
	Timestamps bool
	// Tail limits how many of the latest lines are printed. Negative means all.
	Tail int
}

// Logs prints what a container has written. With Follow, it continues until
// the container exits or ctx ends.
func (e *Engine) Logs(ctx context.Context, name string, opts LogOptions, out, errOut io.Writer) error {
	c, err := e.Containers.Get(name)
	if err != nil {
		return err
	}
	f, err := os.Open(e.Containers.Path(c.ID, "log"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	show := func(line []byte) error {
		var entry logEntry
		if err := json.Unmarshal(line, &entry); err != nil {
			return err
		}
		to, text := out, entry.Text
		if entry.Stream == "stderr" {
			to = errOut
		}
		if opts.Timestamps {
			text = entry.Time.Format(time.RFC3339Nano) + " " + text
		}
		_, err := io.WriteString(to, text)
		return err
	}

	reader := bufio.NewReader(f)
	var partial []byte
	var recent [][]byte
	// The existing lines come first, so that Tail can count back from the end.
	caughtUp := false
	for {
		// Checking this before reading means that no output can slip between
		// the last read and the container's exit.
		current, err := e.Containers.Get(c.ID)
		running := err == nil && current.State.Status == container.Running
		for {
			chunk, err := reader.ReadBytes('\n')
			partial = append(partial, chunk...)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			line := partial
			partial = nil
			if caughtUp || opts.Tail < 0 {
				if err := show(line); err != nil {
					return err
				}
				continue
			}
			recent = append(recent, line)
			if len(recent) > opts.Tail {
				recent = recent[1:]
			}
		}
		for _, line := range recent {
			if err := show(line); err != nil {
				return err
			}
		}
		recent, caughtUp = nil, true
		if !opts.Follow || !running {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pollInterval):
		}
	}
}
