//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/testdb"
)

func TestMeetingOutputCancellation(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	testURL, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf("meeting_output_%d", time.Now().UnixNano())
	params := testURL.Query()
	params.Set("application_name", tag)
	testURL.RawQuery = params.Encode()
	t.Setenv("DATABASE_URL", testURL.String())
	if _, err := conn.Exec(ctx, `INSERT INTO users VALUES ('alice')`); err != nil {
		t.Fatal(err)
	}
	var meetingID string
	err = conn.QueryRow(ctx, `
		WITH m AS (
			INSERT INTO meetings (user_id, file_name, file_data, transcript, summary)
			VALUES ('alice', 'demo', 'demo', repeat('needle ', 600000), repeat('x', 4000000))
			RETURNING id
		)
		INSERT INTO processing_jobs (meeting_id, status, error_message)
		SELECT id, 'failed', repeat('x', 4000000) FROM m RETURNING meeting_id::text`).Scan(&meetingID)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"list"}, {"find", "needle"}, {"get", meetingID}, {"status", meetingID}} {
		t.Run(args[0], func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			defer w.Close()
			fd := w.Fd()
			// A shell hands the process a blocking pipe and may retain its own descriptor.
			if err := syscall.SetNonblock(int(fd), false); err != nil {
				t.Fatal(err)
			}
			var diag bytes.Buffer
			childArgs := append([]string{"-test.run=^TestCLIProcess$", "--", "--user-id", "alice"}, args...)
			cmd := exec.CommandContext(ctx, os.Args[0], childArgs...)
			cmd.Env = append(os.Environ(), "MEETING_TEST_CLI_PROCESS=1")
			cmd.Stdout, cmd.Stderr = w, &diag
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				done <- cmd.Wait()
				close(done)
			}()
			defer func() {
				_ = cmd.Process.Kill()
				<-done
			}()

			if err := r.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var firstPage [4096]byte
			if _, err := io.ReadFull(r, firstPage[:]); err != nil {
				t.Fatal(err)
			}
			if pipeNonblocking(t, fd) {
				t.Error("stdout switched to nonblocking mode during output")
			}
			// PostgreSQL may still list a connection while processing its termination.
			deadline := time.Now().Add(time.Second)
			for {
				var sessions int
				if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE application_name=$1`, tag).Scan(&sessions); err != nil {
					t.Fatal(err)
				}
				if sessions == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("during output: sessions=%d, want 0", sessions)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 || !strings.Contains(diag.String(), "context canceled") {
					t.Fatalf("exit: %v, stderr: %s", err, diag.String())
				}
			case <-time.After(2 * time.Second):
				t.Fatal("output remained blocked after SIGINT")
			}
			if pipeNonblocking(t, fd) {
				t.Error("stdout left in nonblocking mode after exit")
			}
		})
	}
}

func pipeNonblocking(t *testing.T, fd uintptr) bool {
	t.Helper()
	flags, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, syscall.F_GETFL, 0)
	if errno != 0 {
		t.Fatal(errno)
	}
	return flags&syscall.O_NONBLOCK != 0
}

func TestCLIProcess(t *testing.T) {
	if os.Getenv("MEETING_TEST_CLI_PROCESS") != "1" {
		return
	}
	separator := slices.Index(os.Args, "--")
	if separator == -1 {
		t.Fatal("missing process arguments")
	}
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := RunProcess(ctx, os.Args[separator+1:])
	stop()
	os.Exit(code)
}
