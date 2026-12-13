package worker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/demo"
	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/jackc/pgx/v5/pgconn"
)

type testSpeechFunc func(context.Context, []byte) (string, error)

func (f testSpeechFunc) Transcribe(ctx context.Context, data []byte) (string, error) {
	return f(ctx, data)
}

type testJobStore struct {
	writes []string
	fail   func(context.Context, int64, string) error
}

func (s *testJobStore) SaveTranscript(_ context.Context, _, _ int64, _ string) error {
	s.writes = append(s.writes, "transcribed")
	return nil
}

func (s *testJobStore) SaveSummary(_ context.Context, _, _ int64, _ string) error {
	s.writes = append(s.writes, "summarized")
	return nil
}

func (s *testJobStore) CompleteJob(_ context.Context, _ int64) error {
	s.writes = append(s.writes, "completed")
	return nil
}

func (s *testJobStore) FailJob(ctx context.Context, id int64, message string) error {
	return s.fail(ctx, id, message)
}

func TestProcessJobUnit(t *testing.T) {
	clientErr := errors.New("provider detail")
	failingSpeech := testSpeechFunc(func(context.Context, []byte) (string, error) {
		return "", clientErr
	})
	tests := []struct {
		name       string
		speech     SpeechClient
		llm        LLMClient
		wantWrites []string
		wantStage  error
	}{
		{"success", demo.Speech{}, demo.LLM{}, []string{"transcribed", "summarized", "completed"}, nil},
		{"speech failure", failingSpeech, demo.LLM{}, nil, errSpeech},
		{"summary failure", demo.Speech{}, failingTestLLM{err: clientErr}, []string{"transcribed"}, errSummary},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &testJobStore{}
			err := processJob(context.Background(), store, tt.speech, tt.llm, repository.ClaimedJob{}, logger)
			if !errors.Is(err, tt.wantStage) || (tt.wantStage != nil && !errors.Is(err, clientErr)) ||
				!slices.Equal(store.writes, tt.wantWrites) {
				t.Fatalf("writes=%v err=%v; want %v and %v", store.writes, err, tt.wantWrites, tt.wantStage)
			}
		})
	}
}

func TestProcessJobDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	speech := testSpeechFunc(func(ctx context.Context, _ []byte) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	})
	store := &testJobStore{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	err := processJob(ctx, store, speech, demo.LLM{}, repository.ClaimedJob{}, logger)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errSpeech) || len(store.writes) != 0 {
		t.Fatalf("writes=%v err=%v", store.writes, err)
	}
}

func TestFailureWriteRetry(t *testing.T) {
	missingHost := &net.DNSError{IsNotFound: true}
	for _, tc := range []struct {
		name     string
		failures []error
		attempts int
		wantErr  error
	}{
		{"recovered", []error{io.ErrUnexpectedEOF, nil}, 2, nil},
		{"slot freed", []error{&pgconn.PgError{Code: "53300"}, nil}, 2, nil},
		{"permanent DNS", []error{missingHost}, 1, missingHost},
		{"already finalized", []error{io.EOF, repository.ErrJobNotActive}, 2, nil},
		{"permanent", []error{context.Canceled}, 1, context.Canceled},
		{"exhausted", []error{io.EOF, io.EOF, io.EOF}, 3, io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			attempts := 0
			store := &testJobStore{fail: func(ctx context.Context, id int64, message string) error {
				_, bounded := ctx.Deadline()
				if ctx.Err() != nil || !bounded || id != 4 || message != "test failure" {
					t.Fatalf("write: ctx=%v bounded=%t id=%d message=%q", ctx.Err(), bounded, id, message)
				}
				err := tc.failures[attempts]
				attempts++
				return err
			}}
			err := recordJobFailure(ctx, store, 4, "test failure", slog.New(slog.NewTextHandler(io.Discard, nil)))
			if !errors.Is(err, tc.wantErr) || attempts != tc.attempts {
				t.Fatalf("attempts=%d err=%v; want %d and %v", attempts, err, tc.attempts, tc.wantErr)
			}
		})
	}
}

func TestJobLogsHideProviderError(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	store := &testJobStore{fail: func(_ context.Context, _ int64, message string) error {
		if message != "speech recognition failed" {
			t.Fatalf("stored message=%q", message)
		}
		return nil
	}}
	speech := testSpeechFunc(func(context.Context, []byte) (string, error) {
		return "", errors.New("secret recording content")
	})
	handleClaimedJob(context.Background(), store, speech, demo.LLM{}, repository.ClaimedJob{ID: 4, MeetingID: 7}, logger)
	for _, want := range []string{"status=processing", "operation=transcribe", "status=failed", "job_id=4", "meeting_id=7"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("missing %q in logs: %s", want, logs.String())
		}
	}
	if strings.Contains(logs.String(), "secret recording content") {
		t.Fatal("provider details leaked into logs")
	}
}

func TestRetryableFailureWrite(t *testing.T) {
	if !retryableFailureWrite(&pgconn.PgError{Code: "55P03"}) ||
		retryableFailureWrite(&pgconn.PgError{Code: "23514"}) {
		t.Fatal("expected a lock timeout to retry and a check violation to fail immediately")
	}
}

type failingSummaryStore struct{ testJobStore }

func (*failingSummaryStore) SaveSummary(context.Context, int64, int64, string) error {
	return &pgconn.PgError{Code: "23514", Message: "private transcript"}
}

func TestJobWriteDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name     string
		finalErr error
		want     string
	}{
		{"failure write rejected", &pgconn.PgError{Code: "42501", Message: "sensitive detail"}, "sqlstate=42501"},
		{"job already terminal", repository.ErrJobNotActive, "job failure transition skipped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			store := &failingSummaryStore{}
			store.fail = func(context.Context, int64, string) error { return tc.finalErr }
			handleClaimedJob(context.Background(), store, demo.Speech{}, demo.LLM{}, repository.ClaimedJob{ID: 5, MeetingID: 7}, slog.New(slog.NewTextHandler(&logs, nil)))
			for _, want := range []string{"sqlstate=23514", `operation="save summary"`, "job_id=5", "meeting_id=7", tc.want} {
				if !strings.Contains(logs.String(), want) {
					t.Errorf("missing %q: %s", want, logs.String())
				}
			}
			if tc.finalErr != repository.ErrJobNotActive && !strings.Contains(logs.String(), `operation="record job failure"`) {
				t.Error(logs.String())
			}
			for _, bad := range []string{"private transcript", "sensitive detail", "status=failed", "job failure finalized"} {
				if strings.Contains(logs.String(), bad) {
					t.Errorf("unexpected %q", bad)
				}
			}
		})
	}
}
