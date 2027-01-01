package cli

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	barWidth        = 30
	refreshInterval = 80 * time.Millisecond
)

// progress draws one line for each layer, and updates the lines in place when
// the output is a terminal.
type progress struct {
	out *os.File
	tty bool

	mu     sync.Mutex
	order  []string
	status map[string]string
	drawn  int
	last   time.Time
}

func newProgress(out *os.File) *progress {
	return &progress{out: out, tty: isTerminal(out), status: map[string]string{}}
}

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// Update implements image.Progress.
func (p *progress) Update(layer string, done, total int64) {
	if !p.tty {
		return
	}
	filled := 0
	if total > 0 {
		filled = int(min(done, total) * barWidth / total)
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled)
	p.set(layer, fmt.Sprintf("%s %s / %s", bar, formatSize(done), formatSize(total)), false)
}

// Finish implements image.Progress.
func (p *progress) Finish(layer, status string) {
	p.set(layer, status, true)
}

func (p *progress) set(layer, status string, final bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.tty {
		_, _ = fmt.Fprintf(p.out, "%s: %s\n", layer, status)
		return
	}
	if _, ok := p.status[layer]; !ok {
		p.order = append(p.order, layer)
	}
	p.status[layer] = status
	if !final && time.Since(p.last) < refreshInterval {
		return
	}
	p.last = time.Now()
	if p.drawn > 0 {
		_, _ = fmt.Fprintf(p.out, "\x1b[%dA", p.drawn)
	}
	for _, name := range p.order {
		_, _ = fmt.Fprintf(p.out, "\r\x1b[2K%s: %s\n", name, p.status[name])
	}
	p.drawn = len(p.order)
}
