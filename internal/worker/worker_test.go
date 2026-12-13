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
			created, err := repository.CreateMeeting(ctx, conn, "alice", "meeting.txt", []byte("test audio"))
			id := created.MeetingID
			if err != nil {
				t.Fatal(err)
			}
			job, ok, err := repository.ClaimNextJob(ctx, conn)
			if err != nil || !ok || job.MeetingID != id {
				t.Fatalf("claim: meeting=%d ok=%t err=%v", job.MeetingID, ok, err)
			}
			err = processJob(ctx, results, demo.Speech{}, tc.llm, job)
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
