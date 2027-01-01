//go:build !windows && !linux

package instance

import (
	"errors"
	"math"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// inspect reads the start time through sysctl, on macOS and the BSDs.
func inspect(pid int) (processInfo, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return processInfo{}, ErrNotRunning
	}
	started, err := (&process.Process{Pid: int32(pid)}).CreateTime()
	if err != nil || started <= 0 {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return processInfo{}, ErrNotRunning
		}
		return processInfo{}, errors.Join(errors.New("start time is not available"), err)
	}
	return processInfo{id: uint64(started), startedAt: time.UnixMilli(started)}, nil
}
