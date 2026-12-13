package cli

import (
	"context"
	"io"
	"os"
	"time"
)

func writeOutput(ctx context.Context, out io.Writer, write func(io.Writer) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	out, release, err := interruptibleOutput(ctx, out)
	if err != nil {
		return err
	}
	defer release()

	err = write(out)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Wake a blocked pipe write on cancellation. Regular files and in-memory
// writers do not need a pipe deadline.
func interruptibleOutput(ctx context.Context, out io.Writer) (io.Writer, func(), error) {
	file, ok := out.(*os.File)
	if !ok {
		return out, func() {}, nil
	}
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return out, func() {}, nil
	}
	interrupt := func() { _ = file.SetWriteDeadline(time.Now()) }
	release := func() { _ = file.SetWriteDeadline(time.Time{}) }
	if err := file.SetWriteDeadline(time.Time{}); err != nil {
		file, release, err = duplicatePipe(file)
		if err != nil {
			return nil, nil, err
		}
		interrupt = func() { _ = file.Close() }
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		interrupt()
		close(done)
	})
	return file, func() {
		if !stop() {
			<-done
		}
		release()
	}, nil
}
