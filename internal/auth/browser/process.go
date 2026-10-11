package browser

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

type ownedProcess struct {
	cmd            *exec.Cmd
	cancel         context.CancelFunc
	done           chan struct{}
	err            error
	reader, writer *os.File
}

func interactiveArgs(profile, startURL string) []string {
	return []string{"--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check", "--disable-background-mode", startURL}
}

func startInteractive(executable, profile, startURL string) (*ownedProcess, error) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd, err := browserCommand(ctx, executable, profile, interactiveArgs(filepath.Base(profile), startURL))
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, errBrowser
	}
	p := &ownedProcess{cmd: cmd, cancel: cancel, done: make(chan struct{})}
	go func() { p.err = cmd.Wait(); close(p.done) }()
	return p, nil
}

func browserArgs(profile, startURL string) []string {
	return []string{"--user-data-dir=" + profile, "--remote-debugging-pipe", "--no-first-run", "--no-default-browser-check", startURL}
}

func startBrowser(executable, profile string) (*ownedProcess, error) {
	input, write, err := os.Pipe()
	if err != nil {
		return nil, errBrowser
	}
	read, output, err := os.Pipe()
	if err != nil {
		_ = input.Close()
		_ = write.Close()
		return nil, errBrowser
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd, err := browserCommand(ctx, executable, profile, browserArgs(filepath.Base(profile), "about:blank"))
	if err == nil {
		cmd.ExtraFiles = []*os.File{input, output}
		err = cmd.Start()
	}
	_ = input.Close()
	_ = output.Close()
	if err != nil {
		cancel()
		_ = read.Close()
		_ = write.Close()
		return nil, errBrowser
	}
	p := &ownedProcess{cmd: cmd, cancel: cancel, done: make(chan struct{}), reader: read, writer: write}
	go func() { p.err = cmd.Wait(); close(p.done) }()
	return p, nil
}

func browserCommand(ctx context.Context, executable, profile string, args []string) (*exec.Cmd, error) {
	path, err := filepath.Abs(executable)
	if err != nil {
		return nil, errBrowser
	}
	root, err := filepath.Abs(filepath.Dir(profile))
	if err != nil {
		return nil, errBrowser
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, errBrowser
	}
	cmd := exec.CommandContext(ctx, path, args...)
	// Chromium scratch and profile paths share one owned root and stay short for Unix sockets.
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "TMPDIR=.")
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	ownProcessGroup(cmd)
	return cmd, nil
}

func (p *ownedProcess) close() {
	p.cancel()
	stopProcessGroup(p.cmd)
	_ = p.reader.Close()
	_ = p.writer.Close()
	<-p.done
}
