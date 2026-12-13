//go:build !unix && !windows

package cli

import "os"

func duplicatePipe(file *os.File) (*os.File, func(), error) {
	return nil, nil, os.ErrNoDeadline
}
