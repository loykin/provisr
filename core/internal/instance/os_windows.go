package instance

import (
	"errors"
	"fmt"
	"math"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// console is the group that receives console events, named by the PID of the
// process it was created for. Windows reports success even when that process
// has no console to receive the event from.
type console uint32

func (c console) terminate() error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(c))
}

// launched is a process whose children all belong to a job object.
type launched struct {
	console
	cmd *exec.Cmd
	job windows.Handle
}

// launch starts the process suspended, so that it cannot create a child before
// it is in the job.
func launch(cmd *exec.Cmd, detached bool) (_ osProcess, err error) {
	job, err := newJob()
	if err != nil {
		return nil, fmt.Errorf("create job object: %w", err)
	}
	defer func() {
		if err != nil {
			_ = windows.CloseHandle(job)
		}
	}()

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_SUSPENDED
	if detached {
		cmd.SysProcAttr.CreationFlags |= windows.DETACHED_PROCESS
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := uint32(cmd.Process.Pid) // #nosec G115 -- a Windows PID is a DWORD

	var assignErr error
	err = cmd.Process.WithHandle(func(h uintptr) {
		assignErr = windows.AssignProcessToJobObject(job, windows.Handle(h))
	})
	if err = errors.Join(err, assignErr); err == nil {
		err = resume(pid)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("put process into job object: %w", err)
	}
	return &launched{console: console(pid), cmd: cmd, job: job}, nil
}

// newJob creates a job that keeps running when provisr ends. A child that asks
// to leave it may do so; refusing would make that child fail to start.
func newJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// resume lets the only thread of a suspended process run.
func resume(pid uint32) error {
	threads, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(threads) }()
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(threads, &entry); err == nil; err = windows.Thread32Next(threads, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		_, err = windows.ResumeThread(thread)
		_ = windows.CloseHandle(thread)
		return err
	}
	return fmt.Errorf("find thread to resume: %w", err)
}

func (p *launched) wait() Exit {
	err := p.cmd.Wait()
	return Exit{Known: true, Code: p.cmd.ProcessState.ExitCode(), Err: err, At: time.Now()}
}

func (p *launched) kill() error { return windows.TerminateJobObject(p.job, 1) }

func (p *launched) groupEmpty() bool {
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION
	var info struct {
		times                                 [4]int64
		pageFaults, total, active, terminated uint32
	}
	err := windows.QueryInformationJobObject(p.job, windows.JobObjectBasicAccountingInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil)
	return err == nil && info.active == 0
}

func (p *launched) release() { _ = windows.CloseHandle(p.job) }

// adopted is a process without its children: a job cannot be found again after
// the provisr that created it has ended.
type adopted struct {
	console
	process windows.Handle
}

func adopt(pid int, info processInfo) (osProcess, error) {
	h, err := open(pid, windows.SYNCHRONIZE|windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if err != nil {
		return nil, err
	}
	// The PID may have changed hands since it was inspected. From here on the
	// handle keeps it.
	if now, err := inspectHandle(h); err != nil || now.ended || now.id != info.id {
		_ = windows.CloseHandle(h)
		if err != nil {
			return nil, err
		}
		return nil, ErrNotRunning
	}
	return &adopted{console: console(pid), process: h}, nil // #nosec G115 -- checked by open
}

func (p *adopted) wait() Exit {
	_, _ = windows.WaitForSingleObject(p.process, windows.INFINITE)
	return Exit{At: time.Now()}
}

func (p *adopted) kill() error      { return windows.TerminateProcess(p.process, 1) }
func (p *adopted) groupEmpty() bool { return true }
func (p *adopted) release()         { _ = windows.CloseHandle(p.process) }

func open(pid int, access uint32) (windows.Handle, error) {
	if pid <= 0 || int64(pid) > math.MaxUint32 {
		return 0, ErrNotRunning
	}
	h, err := windows.OpenProcess(access, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return 0, ErrNotRunning
	}
	return h, err
}

func inspect(pid int) (processInfo, error) {
	h, err := open(pid, windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION)
	if err != nil {
		return processInfo{}, err
	}
	defer func() { _ = windows.CloseHandle(h) }()
	return inspectHandle(h)
}

func inspectHandle(h windows.Handle) (processInfo, error) {
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return processInfo{}, err
	}
	// An ended process stays visible while anyone holds a handle to it, so only
	// waiting tells whether it runs.
	event, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		return processInfo{}, err
	}
	return processInfo{
		id:        uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime),
		startedAt: time.Unix(0, creation.Nanoseconds()),
		ended:     event == windows.WAIT_OBJECT_0,
	}, nil
}
