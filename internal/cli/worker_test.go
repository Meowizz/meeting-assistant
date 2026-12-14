package cli

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestWaitForDatabase(t *testing.T) {
	refused := &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	auth := &pgconn.PgError{Code: "28P01"}
	starting := &pgconn.PgError{Code: "57P03"}
	unknownHost := &net.DNSError{IsNotFound: true}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	const retryDelay = 500 * time.Millisecond
	for _, tt := range []struct {
		name      string
		responses []error
		want      error
	}{
		{"ready", []error{nil}, nil},
		{"recovers", []error{refused, starting, nil}, nil},
		{"slot freed", []error{&pgconn.PgError{Code: "53300"}, nil}, nil},
		{"invalid password", []error{auth}, auth},
		{"unknown host", []error{unknownHost}, unknownHost},
		{"permanent error after retry", []error{refused, auth}, auth},
		{"attempt limit", []error{refused, starting, syscall.ECONNRESET}, syscall.ECONNRESET},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				attempts := 0
				start := time.Now()
				err := waitForDatabase(t.Context(), func(ctx context.Context) error {
					deadline, ok := ctx.Deadline()
					if !ok || time.Until(deadline) != 5*time.Second {
						t.Fatalf("ping deadline = %v, want 5s from now", deadline)
					}
					if attempts >= len(tt.responses) {
						t.Fatal("unexpected ping attempt")
					}
					if got, want := time.Since(start), time.Duration(attempts)*retryDelay; got != want {
						t.Fatalf("attempt %d starts at %v, want %v", attempts+1, got, want)
					}
					response := tt.responses[attempts]
					attempts++
					return response
				}, retryDelay, logger)
				if !errors.Is(err, tt.want) || attempts != len(tt.responses) {
					t.Fatalf("attempts=%d err=%v; want %d attempts and %v", attempts, err, len(tt.responses), tt.want)
				}
				if got, want := time.Since(start), time.Duration(attempts-1)*retryDelay; got != want {
					t.Fatalf("returns at %v, want %v", got, want)
				}
			})
		})
	}
}

func TestWaitForDatabaseAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	attempts := 0
	err := waitForDatabase(ctx, func(context.Context) error {
		attempts++
		return nil
	}, 500*time.Millisecond, logger)
	if !errors.Is(err, context.Canceled) || attempts != 0 {
		t.Fatalf("attempts=%d err=%v; want no attempts and context canceled", attempts, err)
	}
}

func TestWaitForDatabaseCancelsInProgress(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tt := range []struct {
		name string
		ping func(context.Context) error
	}{
		{"during ping", func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}},
		{"during backoff", func(context.Context) error {
			return syscall.ECONNREFUSED
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				start := time.Now()
				attempts := 0
				done := make(chan error, 1)
				go func() {
					done <- waitForDatabase(ctx, func(pingCtx context.Context) error {
						attempts++
						return tt.ping(pingCtx)
					}, 500*time.Millisecond, logger)
				}()

				synctest.Wait()
				if attempts != 1 {
					t.Fatalf("before cancellation: attempts=%d, want 1", attempts)
				}
				select {
				case err := <-done:
					t.Fatalf("returned before cancellation: %v", err)
				default:
				}
				cancel()
				synctest.Wait()
				select {
				case err := <-done:
					if !errors.Is(err, context.Canceled) || attempts != 1 || time.Since(start) != 0 {
						t.Fatalf("attempts=%d err=%v elapsed=%v; want one attempt, context canceled and no clock advance",
							attempts, err, time.Since(start))
					}
				default:
					t.Fatal("did not return after cancellation")
				}
			})
		})
	}
}

func TestWaitForDatabaseTimeouts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		start := time.Now()
		var durations []time.Duration
		err := waitForDatabase(t.Context(), func(ctx context.Context) error {
			pingStarted := time.Now()
			<-ctx.Done()
			durations = append(durations, time.Since(pingStarted))
			return ctx.Err()
		}, 500*time.Millisecond, logger)

		want := []time.Duration{5 * time.Second, 5 * time.Second, time.Second}
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 12*time.Second || !slices.Equal(durations, want) {
			t.Fatalf("err=%v elapsed=%v ping durations=%v; want deadline exceeded after 12s with pings %v",
				err, time.Since(start), durations, want)
		}
	})
}
