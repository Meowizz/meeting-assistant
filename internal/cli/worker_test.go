package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestWaitForDatabase(t *testing.T) {
	refused := &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	auth := &pgconn.PgError{Code: "28P01"}
	starting := &pgconn.PgError{Code: "57P03"}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tt := range []struct {
		name      string
		responses []error
		want      error
	}{
		{"ready", []error{nil}, nil},
		{"recovers", []error{refused, starting, nil}, nil},
		{"slot freed", []error{&pgconn.PgError{Code: "53300"}, nil}, nil},
		{"invalid password", []error{auth}, auth},
		{"attempt limit", []error{refused, refused, refused}, refused},
	} {
		t.Run(tt.name, func(t *testing.T) {
			attempts := 0
			err := waitForDatabase(context.Background(), func(ctx context.Context) error {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 5*time.Second {
					t.Fatalf("ping attempt has no bounded deadline: %v", deadline)
				}
				if attempts == len(tt.responses) {
					t.Fatal("unexpected ping attempt")
				}
				err := tt.responses[attempts]
				attempts++
				return err
			}, 0, logger)
			if !errors.Is(err, tt.want) || attempts != len(tt.responses) {
				t.Fatalf("attempts=%d err=%v; want %d attempts and %v", attempts, err, len(tt.responses), tt.want)
			}
		})
	}
}

func TestWaitForDatabaseCancelsBackoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	attempts := 0
	err := waitForDatabase(ctx, func(context.Context) error {
		attempts++
		return syscall.ECONNREFUSED
	}, time.Hour, logger)
	if !errors.Is(err, context.DeadlineExceeded) || attempts != 1 {
		t.Fatalf("attempts=%d err=%v; want one attempt and deadline exceeded", attempts, err)
	}
}
