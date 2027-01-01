package instance

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/tklauser/go-sysconf"
)

// inspect reads the start time from /proc. It is counted in clock ticks since
// boot, which identify the process even when the system clock is changed.
func inspect(pid int) (processInfo, error) {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return processInfo{}, ErrNotRunning
	}
	if err != nil {
		return processInfo{}, err
	}
	// The name in parentheses may contain anything; the state follows it, and
	// the start time is 19 fields after the state.
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) < 20 {
		return processInfo{}, fmt.Errorf("unexpected format of /proc/%d/stat", pid)
	}
	ticks, err := strconv.ParseUint(string(fields[19]), 10, 63)
	if err != nil {
		return processInfo{}, err
	}
	boot, err := bootTime()
	if err != nil {
		return processInfo{}, err
	}
	perSecond, err := sysconf.Sysconf(sysconf.SC_CLK_TCK)
	if err != nil || perSecond <= 0 {
		perSecond = 100
	}
	sinceBoot := time.Duration(ticks) * (time.Second / time.Duration(perSecond))
	return processInfo{
		id:        ticks,
		startedAt: time.Unix(boot, 0).Add(sinceBoot),
		ended:     fields[0][0] == 'Z' || fields[0][0] == 'X',
	}, nil
}

func bootTime() (int64, error) {
	stat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, err
	}
	for line := range bytes.Lines(stat) {
		if value, ok := bytes.CutPrefix(line, []byte("btime ")); ok {
			return strconv.ParseInt(string(bytes.TrimSpace(value)), 10, 64)
		}
	}
	return 0, errors.New("no boot time in /proc/stat")
}
