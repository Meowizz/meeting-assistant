package cli

import (
	"bytes"
	"context"
	"io"
	"os"
)

func writeOutput(ctx context.Context, out io.Writer, write func(io.Writer) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := write(out)
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func processStdout(ctx context.Context) io.Writer {
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return os.Stdout
	}
	return processPipeWriter{ctx: ctx, stdout: os.Stdout}
}

type processPipeWriter struct {
	ctx    context.Context
	stdout *os.File
}

func (w processPipeWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}

	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	// Only the process entry point uses this writer. If cancellation wins,
	// the write owns its buffer until it completes or the process exits.
	buffer := bytes.Clone(data)
	go func() {
		n, err := w.stdout.Write(buffer)
		done <- result{n: n, err: err}
	}()
	select {
	case written := <-done:
		return written.n, written.err
	case <-w.ctx.Done():
		return 0, w.ctx.Err()
	}
}
