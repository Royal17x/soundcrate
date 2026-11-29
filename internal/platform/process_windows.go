//go:build windows

package platform

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CmdSpec describes a subprocess invocation. Arguments are always passed as an
// array; no shell is involved.
type CmdSpec struct {
	Path string
	Args []string
	Dir  string
	Env  []string
}

// Process wraps a child process and a Windows Job Object so that cancelling a
// download also terminates yt-dlp's own children (for example ffmpeg).
type Process struct {
	cmd      *exec.Cmd
	job      windows.Handle
	stdout   io.ReadCloser
	stderr   io.ReadCloser
	waitDone chan struct{}
	jobMu    sync.Mutex
	exited   bool
	killOnce sync.Once
	killErr  error
}

// StartProcess starts a process in its own Job Object.
func StartProcess(ctx context.Context, spec CmdSpec) (*Process, error) {
	if spec.Path == "" {
		return nil, fmt.Errorf("пустой путь к исполняемому файлу")
	}
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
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
	p.job = createKillOnCloseJob()
	if p.job != 0 {
		handle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
		if err == nil {
			err = windows.AssignProcessToJobObject(p.job, handle)
			_ = windows.CloseHandle(handle)
		}
		if err != nil {
			_ = windows.CloseHandle(p.job)
			p.job = 0
		}
	}
	go func() {
		select {
		case <-ctx.Done():
			_ = p.Kill()
		case <-p.waitDone:
		}
	}()
	return p, nil
}

func createKillOnCloseJob() windows.Handle {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0
	}
	return job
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

// Kill terminates the process tree.
func (p *Process) Kill() error {
	p.killOnce.Do(func() {
		p.jobMu.Lock()
		defer p.jobMu.Unlock()
		if p.exited {
			return
		}
		if p.job != 0 {
			p.killErr = windows.TerminateJobObject(p.job, 1)
			return
		}
		if p.cmd.Process != nil {
			// Fallback when Job Objects are unavailable: taskkill /T also
			// terminates children. It is invoked without a shell.
			kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(p.cmd.Process.Pid))
			kill.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
			p.killErr = kill.Run()
			if p.killErr != nil {
				p.killErr = p.cmd.Process.Kill()
			}
		}
	})
	return p.killErr
}

// Wait waits for the process and releases the Job Object.
func (p *Process) Wait() error {
	err := p.cmd.Wait()
	close(p.waitDone)
	p.jobMu.Lock()
	defer p.jobMu.Unlock()
	p.exited = true
	if p.job != 0 {
		_ = windows.CloseHandle(p.job)
		p.job = 0
	}
	return err
}
