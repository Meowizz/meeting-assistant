package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Each recognition occupies a worker until the test releases it or cancels the loop.
type gatedSpeech struct {
	started chan struct{}
	release chan error
}

func (s gatedSpeech) Transcribe(ctx context.Context, data []byte) (string, error) {
	select {
	case s.started <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case err := <-s.release:
		return demoTranscript, err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestWorkerLimitAndShutdown(t *testing.T) {
	ctx, conn, dsn := setupTestPostgres(t)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for range 4 {
		if _, err := createMeeting(ctx, conn, "alice", "demo.txt", []byte("demo")); err != nil {
			t.Fatal(err)
		}
	}
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	speech := gatedSpeech{make(chan struct{}, 4), make(chan error, 1)}
	go func() {
		defer close(done)
		runWorker(workerCtx, pool, speech, mockLLMClient{}, 2, time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	defer func() { stop(); <-done }()
	waitForSpeech := func() {
		t.Helper()
		select {
		case <-speech.started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	waitForSpeech()
	waitForSpeech()
	var processing int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM processing_jobs WHERE status = 'processing'").Scan(&processing); err != nil || processing != 2 {
		t.Fatalf("processing=%d err=%v, want 2", processing, err)
	}

	speech.release <- errors.New("private provider detail")
	waitForSpeech()
	stop()
	<-done
	var canceled, failed, queued int
	err = conn.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE status='failed' AND error_message='speech recognition failed: canceled'),
		       count(*) FILTER (WHERE status='failed' AND error_message='speech recognition failed'),
		       count(*) FILTER (WHERE status='created')
		FROM processing_jobs`).Scan(&canceled, &failed, &queued)
	if err != nil || canceled != 2 || failed != 1 || queued != 1 {
		t.Fatalf("canceled=%d failed=%d queued=%d err=%v; want 2,1,1", canceled, failed, queued, err)
	}
}

func TestWorkerCommandProcessesLoad(t *testing.T) {
	ctx, conn, dsn := setupTestPostgres(t)
	t.Setenv("DATABASE_URL", dsn)
	workerCtx, stop := context.WithCancel(ctx)
	var logs bytes.Buffer
	done := make(chan struct{})
	var code int
	go func() {
		defer close(done)
		code = runWithContext(workerCtx, []string{"worker", "--workers", "1"}, io.Discard, &logs)
	}()
	defer func() {
		stop()
		<-done
		if code != 0 {
			t.Errorf("worker exit=%d: %s", code, logs.String())
		}
	}()
	path := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(path, []byte("demo"), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--user-id", "alice", "load", path}, &stdout, &stderr); code != 0 {
		t.Fatalf("load: %s", stderr.String())
	}
	var meetingID int64
	if _, err := fmt.Sscanf(stdout.String(), "Meeting ID is %d", &meetingID); err != nil {
		t.Fatal(err)
	}
	for {
		var complete bool
		err := conn.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM processing_jobs j JOIN meetings m ON m.id=j.meeting_id
			WHERE j.status='completed' AND m.transcript=$1 AND m.summary=$2)`, demoTranscript, demoSummary).Scan(&complete)
		if err != nil {
			t.Fatal(err)
		}
		if complete {
			stdout.Reset()
			code := run([]string{"--user-id", "alice", "status", strconv.FormatInt(meetingID, 10)}, &stdout, &stderr)
			if code != 0 || !strings.Contains(stdout.String(), "Status: completed\n") {
				t.Fatalf("status: exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-done:
			t.Fatalf("worker stopped early: %s", logs.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestInvalidWorkerCount(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"worker", "--workers", "0"}, io.Discard, &stderr); code == 0 || !strings.Contains(stderr.String(), "--workers") {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
}
