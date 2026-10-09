package harness

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Stream is a running stream command, read one record at a time.
type Stream struct {
	l      *Lane
	args   []string
	cmd    *exec.Cmd
	stderr bytes.Buffer
	lines  chan []byte
	exited chan struct{}
}

// Stream starts a stream command; it ends with Interrupt, or with the lane.
func (l *Lane) Stream(args ...string) *Stream {
	l.T.Helper()
	s := &Stream{l: l, args: args, lines: make(chan []byte, 1024), exited: make(chan struct{})}
	s.cmd = exec.CommandContext(l.T.Context(), l.bin, args...)
	s.cmd.Env = l.Roots.Env()
	s.cmd.Stderr = &s.stderr
	out, err := s.cmd.StdoutPipe()
	if err == nil {
		err = s.cmd.Start()
	}
	if err != nil {
		l.T.Fatalf("%s: %s", l.command(args), l.Redact(err.Error()))
	}
	go func() {
		defer close(s.lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
		for sc.Scan() {
			s.lines <- bytes.Clone(sc.Bytes())
		}
	}()
	go func() {
		_ = s.cmd.Wait()
		close(s.exited)
	}()
	l.T.Cleanup(func() {
		_ = s.cmd.Process.Kill()
		<-s.exited
	})
	return s
}

// Next returns the next record line, waiting until ctx ends.
func (s *Stream) Next(ctx context.Context) ([]byte, error) {
	select {
	case line, ok := <-s.lines:
		if !ok {
			<-s.exited
			return nil, fmt.Errorf("%s ended (exit %d): %s", s.l.command(s.args), s.cmd.ProcessState.ExitCode(),
				s.l.Redact(s.stderr.String()))
		}
		return line, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("%s: no record: %w", s.l.command(s.args), ctx.Err())
	}
}

// Interrupt sends SIGINT, waits for the process to end, and returns its exit
// code and stderr, redacted.
func (s *Stream) Interrupt(timeout time.Duration) (int, string, error) {
	if err := s.cmd.Process.Signal(os.Interrupt); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return 0, "", err
	}
	select {
	case <-s.exited:
	case <-time.After(timeout):
		_ = s.cmd.Process.Signal(syscall.SIGKILL)
		<-s.exited
		return 0, "", fmt.Errorf("%s did not end within %s of SIGINT", s.l.command(s.args), timeout)
	}
	return s.cmd.ProcessState.ExitCode(), s.l.Redact(s.stderr.String()), nil
}
