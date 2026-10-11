package browser

import (
	"context"
	"io"
	"os"
	"os/exec"
)

type ownedProcess struct {
	cmd            *exec.Cmd
	cancel         context.CancelFunc
	done           chan struct{}
	reader, writer *os.File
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
	cmd := exec.CommandContext(ctx, executable, browserArgs(profile, "about:blank")...)
	cmd.ExtraFiles = []*os.File{input, output}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	ownProcessGroup(cmd)
	err = cmd.Start()
	_ = input.Close()
	_ = output.Close()
	if err != nil {
		cancel()
		_ = read.Close()
		_ = write.Close()
		return nil, errBrowser
	}
	p := &ownedProcess{cmd: cmd, cancel: cancel, done: make(chan struct{}), reader: read, writer: write}
	go func() { _ = cmd.Wait(); close(p.done) }()
	return p, nil
}

func (p *ownedProcess) close() {
	p.cancel()
	stopProcessGroup(p.cmd)
	_ = p.reader.Close()
	_ = p.writer.Close()
	<-p.done
}
