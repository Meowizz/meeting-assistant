package cli

import (
	"os"
	"syscall"
)

// Closing the private pipe handle interrupts synchronous Windows pipe writes.
func duplicatePipe(file *os.File) (*os.File, func(), error) {
	proc, err := syscall.GetCurrentProcess()
	if err != nil {
		return nil, nil, err
	}
	var handle syscall.Handle
	if err := syscall.DuplicateHandle(proc, syscall.Handle(file.Fd()), proc, &handle, 0, false, syscall.DUPLICATE_SAME_ACCESS); err != nil {
		return nil, nil, err
	}
	pipe := os.NewFile(uintptr(handle), file.Name())
	return pipe, func() { _ = pipe.Close() }, nil
}
