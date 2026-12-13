//go:build unix

package cli

import (
	"os"
	"syscall"
	"time"
)

// Shells normally pass stdout as a blocking descriptor. Register a nonblocking
// duplicate with Go's poller, then restore the shared flags before returning.
func duplicatePipe(file *os.File) (*os.File, func(), error) {
	syscall.ForkLock.RLock()
	fd, err := syscall.Dup(int(file.Fd()))
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, err
	}
	if err := syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return nil, nil, err
	}
	pipe := os.NewFile(uintptr(fd), file.Name())
	release := func() {
		_ = pipe.Close()
		_ = syscall.SetNonblock(int(file.Fd()), false)
	}
	if err := pipe.SetWriteDeadline(time.Time{}); err != nil {
		release()
		return nil, nil, err
	}
	return pipe, release, nil
}
