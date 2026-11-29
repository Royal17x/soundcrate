//go:build !windows

package platform

import (
	"context"
	"io"
	"os/exec"
	"sync"
	"syscall"
)

// CmdSpec describes a subprocess invocation.
type CmdSpec struct {
	Path string
	Args []string
	Dir  string
	Env  []string
}

// Process is a non-Windows fallback used for development and tests.
type Process struct {
	cmd      *exec.Cmd
	stdout   io.ReadCloser
	stderr   io.ReadCloser
	waitDone chan struct{}
	killOnce sync.Once
}

// StartProcess starts a process in its own process group.
func StartProcess(ctx context.Context, spec CmdSpec) (*Process, error) {
	cmd := exec.CommandContext(ctx, spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Process{cmd: cmd, stdout: stdout, stderr: stderr, waitDone: make(chan struct{})}
	go func() {
		select {
		case <-ctx.Done():
			_ = p.Kill()
		case <-p.waitDone:
		}
	}()
	return p, nil
}

// Stdout returns the process standard output pipe.
func (p *Process) Stdout() io.ReadCloser { return p.stdout }

// Stderr returns the process standard error pipe.
func (p *Process) Stderr() io.ReadCloser { return p.stderr }

// Pid returns the process ID.
func (p *Process) Pid() int {
	if p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Kill terminates the process group.
func (p *Process) Kill() error {
	var err error
	p.killOnce.Do(func() {
		if p.cmd.Process == nil {
			return
		}
		err = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		if err != nil {
			err = p.cmd.Process.Kill()
		}
	})
	return err
}

// Wait waits for the process.
func (p *Process) Wait() error {
	err := p.cmd.Wait()
	close(p.waitDone)
	return err
}
