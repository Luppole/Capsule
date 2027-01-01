package engine

import (
	"io"
	"os"
	"os/signal"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/Luppole/Capsule/internal/sandbox"
	"github.com/Luppole/Capsule/internal/terminal"
)

// Streams connects a program's input and output. Nil fields are not connected.
type Streams struct {
	In       io.Reader
	Out, Err io.Writer
	// Terminal is the user's own terminal, if the program should take it over.
	Terminal *os.File
}

func (s Streams) size() terminal.Size {
	if s.Terminal == nil {
		return terminal.Size{}
	}
	size, _ := terminal.GetSize(s.Terminal)
	return size
}

// connection carries data between Streams and a program.
type connection struct {
	streams Streams
	// child holds the program's side, which this process closes once the
	// program has its own copy.
	child sandbox.Stdio
	// console is where the program sends the master side of its terminal.
	console *os.File
	master  *os.File
	input   *os.File
	outputs []pipe

	copies  sync.WaitGroup
	cleanup []func()
}

type pipe struct {
	from *os.File
	to   io.Writer
}

func connect(tty bool, streams Streams) (*connection, error) {
	c := &connection{streams: streams}
	var err error
	if tty {
		// The program switches to its own terminal before it prints anything.
		if c.child.In, err = os.Open(os.DevNull); err != nil {
			return nil, err
		}
		if c.console, c.child.Console, err = terminal.SocketPair(); err != nil {
			c.close()
			return nil, err
		}
		return c, nil
	}
	if streams.In == nil {
		c.child.In, err = os.Open(os.DevNull)
	} else {
		c.child.In, c.input, err = os.Pipe()
	}
	if err != nil {
		return nil, err
	}
	for _, output := range []struct {
		child **os.File
		to    io.Writer
	}{{&c.child.Out, streams.Out}, {&c.child.Err, streams.Err}} {
		r, w, err := os.Pipe()
		if err != nil {
			c.close()
			return nil, err
		}
		*output.child = w
		c.outputs = append(c.outputs, pipe{r, output.to})
	}
	return c, nil
}

// start begins copying. Call it once the program is running.
func (c *connection) start() error {
	c.closeChild()
	if c.console != nil {
		master, err := terminal.Receive(c.console)
		if err != nil {
			return err
		}
		c.master, c.input = master, master
		c.outputs = []pipe{{master, c.streams.Out}}
	}
	for _, output := range c.outputs {
		c.copies.Go(func() {
			to := output.to
			if to == nil {
				to = io.Discard
			}
			// Reading a terminal fails once its program is gone. If writing
			// fails, keep reading so that the program does not block.
			if _, err := io.Copy(to, output.from); err != nil {
				_, _ = io.Copy(io.Discard, output.from)
			}
		})
	}
	if c.streams.Terminal != nil && c.master != nil {
		restore, err := terminal.MakeRaw(c.streams.Terminal)
		if err != nil {
			return err
		}
		c.cleanup = append(c.cleanup, restore, c.followSize())
	}
	if c.streams.In != nil {
		// This may stay blocked on the user's input after the program ends.
		go func() {
			_, _ = io.Copy(c.input, c.streams.In)
			if c.master == nil {
				_ = c.input.Close()
			}
		}()
	}
	return nil
}

// followSize keeps the program's terminal as large as the user's.
func (c *connection) followSize() (stop func()) {
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, unix.SIGWINCH)
	go func() {
		for range resized {
			if size, err := terminal.GetSize(c.streams.Terminal); err == nil {
				_ = terminal.SetSize(c.master, size)
			}
		}
	}()
	return func() { signal.Stop(resized); close(resized) }
}

// finish waits for the remaining output. Call it once the program has ended.
func (c *connection) finish() {
	c.copies.Wait()
	c.close()
}

func (c *connection) close() {
	c.closeChild()
	for _, fn := range c.cleanup {
		fn()
	}
	c.cleanup = nil
	if c.console != nil {
		_ = c.console.Close()
	}
	if c.input != nil {
		_ = c.input.Close()
	}
	for _, output := range c.outputs {
		_ = output.from.Close()
	}
}

func (c *connection) closeChild() {
	for _, f := range []*os.File{c.child.In, c.child.Out, c.child.Err, c.child.Console} {
		if f != nil {
			_ = f.Close()
		}
	}
	c.child = sandbox.Stdio{}
}
