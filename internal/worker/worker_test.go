package worker

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/demo"
	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/Meowizz/meeting-assistant/internal/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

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
		return demo.Transcript, err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestWorkerLimitAndShutdown(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for range 4 {
		if _, err := repository.CreateMeeting(ctx, conn, "alice", "demo.txt", []byte("demo")); err != nil {
			t.Fatal(err)
		}
	}
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	speech := gatedSpeech{make(chan struct{}, 4), make(chan error, 1)}
	go func() {
		defer close(done)
		Run(workerCtx, pool, speech, demo.LLM{}, 2, time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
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

func TestShutdownWhileClaimIsBlocked(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	created, err := repository.CreateMeeting(ctx, conn, "alice", "meeting.txt", []byte("demo"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "LOCK TABLE processing_jobs IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	workerCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(workerCtx, pool, demo.Speech{}, demo.LLM{}, 1, time.Millisecond, logger)
	}()
	defer func() { stop(); <-done }()

	for {
		var waiting bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE relation = 'processing_jobs'::regclass AND NOT granted
		)`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("worker did not stop while the queue was locked")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
	status, err := repository.GetMeetingStatus(ctx, conn, "alice", created.MeetingID)
	if err != nil || status.Status != "created" {
		t.Fatalf("after shutdown: status=%q err=%v, want created", status.Status, err)
	}

	job, ok, err := repository.ClaimNextJob(ctx, pool)
	if err != nil || !ok || job.ID != created.JobID {
		t.Fatalf("next claim: job=%d ok=%v err=%v, want job %d", job.ID, ok, err, created.JobID)
	}
	handleClaimedJob(ctx, repository.NewJobResults(pool), demo.Speech{}, demo.LLM{}, job, logger)
	status, err = repository.GetMeetingStatus(ctx, conn, "alice", created.MeetingID)
	if err != nil || status.Status != "completed" {
		t.Fatalf("after processing: status=%q err=%v, want completed", status.Status, err)
	}
}

func TestProcessJobPostgres(t *testing.T) {
	ctx, conn, _ := testdb.Setup(t)
	results := repository.NewJobResults(conn)
	llmErr := errors.New("test LLM failure")
	cases := []struct {
		name        string
		llm         LLMClient
		wantErr     error
		wantStatus  string
		wantSummary string
	}{
		{"success", demo.LLM{}, nil, "completed", demo.Summary},
		{"LLM failure", failingTestLLM{err: llmErr}, llmErr, "transcribed", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idCreated, err := repository.CreateMeeting(ctx, conn, "alice", "meeting.txt", []byte("test audio"))
			id := idCreated.MeetingID
			if err != nil {
				t.Fatal(err)
			}
			job, ok, err := repository.ClaimNextJob(ctx, conn)
			if err != nil || !ok || job.MeetingID != id {
				t.Fatalf("claim: meeting=%d ok=%t err=%v", job.MeetingID, ok, err)
			}
			err = processJob(ctx, results, demo.Speech{}, tc.llm, job, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("process job: err=%v, want %v", err, tc.wantErr)
			}
			var status, transcript, summary string
			err = conn.QueryRow(ctx, `
				SELECT j.status, m.transcript, coalesce(m.summary, '')
				FROM meetings AS m JOIN processing_jobs AS j ON j.meeting_id = m.id
				WHERE m.id = $1`, id).Scan(&status, &transcript, &summary)
			if err != nil {
				t.Fatal(err)
			}
			if status != tc.wantStatus || transcript != demo.Transcript || summary != tc.wantSummary {
				t.Fatalf("status=%q transcript=%q summary=%q; want %q %q %q",
					status, transcript, summary, tc.wantStatus, demo.Transcript, tc.wantSummary)
			}
		})
	}
}

type failingTestLLM struct {
	demo.LLM
	err error
}

func (c failingTestLLM) Summarize(context.Context, string) (string, error) {
	return "", c.err
}

func TestRecordFailureAfterPostgresLockTimeout(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	created, err := repository.CreateMeeting(ctx, conn, "alice", "meeting.txt", []byte("demo"))
	if err != nil {
		t.Fatal(err)
	}
	job, ok, err := repository.ClaimNextJob(ctx, conn)
	if err != nil || !ok || job.ID != created.JobID {
		t.Fatalf("claim: job=%+v ok=%v err=%v", job, ok, err)
	}

	blocker, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Close(context.Background())
	tx, err := blocker.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var locked int64
	if err := tx.QueryRow(ctx, "SELECT id FROM processing_jobs WHERE id = $1 FOR UPDATE", job.ID).Scan(&locked); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "SET lock_timeout = '50ms'"); err != nil {
		t.Fatal(err)
	}

	results := repository.NewJobResults(conn)
	attempts := 0
	store := &testJobStore{fail: func(ctx context.Context, id int64, message string) error {
		attempts++
		err := results.FailJob(ctx, id, message)
		if attempts == 1 {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
				t.Fatalf("expected PostgreSQL lock timeout, got %v", err)
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}
		}
		return err
	}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := recordJobFailure(ctx, store, job.ID, "test failure", logger); err != nil || attempts != 2 {
		t.Fatalf("attempts=%d err=%v", attempts, err)
	}
	status, err := repository.GetMeetingStatus(ctx, conn, "alice", created.MeetingID)
	if err != nil || status.Status != "failed" || status.ErrorMessage == nil || *status.ErrorMessage != "test failure" {
		t.Fatalf("status=%+v err=%v", status, err)
	}
}
