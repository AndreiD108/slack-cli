package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"

	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

type terminal struct {
	in  *os.File
	out io.Writer
}

// NewTerminal returns the human's terminal on in, writing prompts to out, for the
// command named by path ("slack-cli auth login <workspace>"). It fails as usage when
// in is not a terminal: an agent is running the command.
func NewTerminal(path string, in *os.File, out io.Writer) (ceremony.Prompter, error) {
	if !term.IsTerminal(int(in.Fd())) {
		return nil, failure.New(failure.Usage, path+" reads secrets from a terminal; stdin is not one",
			"ask the human to run `"+path+"` in their own terminal; agents cannot")
	}
	return &terminal{in: in, out: out}, nil
}

func (t *terminal) Say(text string) { _, _ = fmt.Fprintln(t.out, text) }

// Secret turns echo off and back on in the calling goroutine; only the line
// read runs in the background, so a cancel can never leave echo off.
func (t *terminal) Secret(ctx context.Context, prompt string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	fd := int(t.in.Fd())
	saved, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return "", failure.Wrap(failure.Internal, "cannot read the terminal state", "rerun in a regular terminal", err)
	}
	quiet := *saved
	quiet.Lflag &^= unix.ECHO
	quiet.Lflag |= unix.ICANON | unix.ISIG
	quiet.Iflag |= unix.ICRNL
	if err := unix.IoctlSetTermios(fd, ioctlSetTermios, &quiet); err != nil {
		return "", failure.Wrap(failure.Internal, "cannot turn off terminal echo", "rerun in a regular terminal", err)
	}
	defer func() { _ = unix.IoctlSetTermios(fd, ioctlSetTermios, saved) }()

	_, _ = fmt.Fprint(t.out, prompt)
	type result struct {
		line string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		line, err := readLine(t.in)
		done <- result{line, err}
	}()
	select {
	case r := <-done:
		_, _ = fmt.Fprintln(t.out)
		if r.err != nil {
			return "", failure.Wrap(failure.Usage, "cannot read from the terminal", "rerun in a regular terminal", r.err)
		}
		return r.line, nil
	case <-ctx.Done():
		_, _ = fmt.Fprintln(t.out)
		return "", ctx.Err()
	}
}

// Line reads one echoed line; a cancel abandons the read.
func (t *terminal) Line(ctx context.Context, prompt string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	_, _ = fmt.Fprint(t.out, prompt)
	type result struct {
		line string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		line, err := readLine(t.in)
		done <- result{line, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return "", failure.Wrap(failure.Usage, "cannot read from the terminal", "rerun in a regular terminal", r.err)
		}
		return r.line, nil
	case <-ctx.Done():
		_, _ = fmt.Fprintln(t.out)
		return "", ctx.Err()
	}
}

// readLine reads up to a newline one byte at a time, so nothing past the line
// is consumed.
func readLine(in io.Reader) (string, error) {
	var b strings.Builder
	buf := make([]byte, 1)
	for {
		n, err := in.Read(buf)
		if n == 1 {
			if buf[0] == '\n' {
				return strings.TrimRight(b.String(), "\r"), nil
			}
			b.WriteByte(buf[0])
		}
		if errors.Is(err, io.EOF) && b.Len() > 0 {
			return strings.TrimRight(b.String(), "\r"), nil
		}
		if err != nil {
			return "", err
		}
	}
}
