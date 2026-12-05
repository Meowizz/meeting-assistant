package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func setupTestPostgres(t *testing.T) (context.Context, *pgx.Conn, string) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a PostgreSQL URL to run the integration test")
	}
	testURL, err := url.Parse(dsn)
	if err != nil || (testURL.Scheme != "postgres" && testURL.Scheme != "postgresql") {
		t.Fatal("TEST_DATABASE_URL must be a PostgreSQL URL")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })

	schema := fmt.Sprintf("meeting_test_%d", time.Now().UnixNano())
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(cleanup, "DROP SCHEMA "+quotedSchema+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	if _, err := conn.Exec(ctx, "SET search_path TO "+quotedSchema+", public"); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("migrations/000001_init.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}

	params := testURL.Query()
	params.Set("search_path", schema+",public")
	testURL.RawQuery = params.Encode()
	return ctx, conn, testURL.String()
}

func TestLoadPostgres(t *testing.T) {
	ctx, conn, dsn := setupTestPostgres(t)
	t.Setenv("DATABASE_URL", dsn)
	sample := []byte("Тестовая встреча\n")
	path := filepath.Join(t.TempDir(), "meeting.txt")
	if err := os.WriteFile(path, sample, 0600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	for range 2 {
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"--user-id", "alice", "load", path}, &stdout, &stderr); code != 0 {
			t.Fatalf("load failed with code %d: %s", code, stderr.String())
		}
		fields := strings.Fields(stdout.String())
		if len(fields) == 0 {
			t.Fatal("load did not print a meeting ID")
		}
		id, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
		if err != nil || id <= 0 {
			t.Fatalf("load output has no valid meeting ID: %q", stdout.String())
		}
		var user, filename, status string
		var data []byte
		err = conn.QueryRow(ctx, `
			SELECT m.user_id, m.file_name, m.file_data, j.status
			FROM meetings m JOIN processing_jobs j ON j.meeting_id = m.id
			WHERE m.id = $1`, id).Scan(&user, &filename, &data, &status)
		if err != nil {
			t.Fatal(err)
		}
		if user != "alice" || filename != "meeting.txt" || !bytes.Equal(data, sample) || status != "created" {
			t.Fatalf("unexpected saved meeting: user=%q file=%q data=%q status=%q", user, filename, data, status)
		}
	}

	// Reject new jobs so the third insert fails after the user and meeting inserts.
	if _, err := conn.Exec(ctx, "ALTER TABLE processing_jobs ADD CHECK (meeting_id < 0) NOT VALID"); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--user-id", "bob", "load", path}, &stdout, &stderr); code == 0 || stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatalf("failed load returned code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	var users, meetings, jobs int
	err := conn.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM users),
		       (SELECT count(*) FROM meetings),
		       (SELECT count(*) FROM processing_jobs)`).Scan(&users, &meetings, &jobs)
	if err != nil {
		t.Fatal(err)
	}
	if users != 1 || meetings != 2 || jobs != 2 {
		t.Fatalf("after rollback: users=%d meetings=%d jobs=%d, want 1/2/2", users, meetings, jobs)
	}
}

func TestClaimNextJobPostgres(t *testing.T) {
	ctx, conn, dsn := setupTestPostgres(t)
	secondConn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer secondConn.Close(context.Background())

	files := make(map[int64]string)
	for _, data := range []string{"first meeting", "second meeting"} {
		id, err := createMeeting(ctx, conn, "alice", "meeting.txt", []byte(data))
		if err != nil {
			t.Fatal(err)
		}
		files[id] = data
	}

	// Hold the oldest row lock so the other connection must skip it.
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var lockedID int64
	if err := tx.QueryRow(ctx, "SELECT id FROM processing_jobs ORDER BY id LIMIT 1 FOR UPDATE").Scan(&lockedID); err != nil {
		t.Fatal(err)
	}
	second, ok, err := claimNextJob(ctx, secondConn)
	if err != nil || !ok || second.ID <= lockedID || string(second.FileData) != files[second.MeetingID] {
		t.Fatalf("claim with oldest row locked: job=%+v ok=%t err=%v; locked ID=%d", second, ok, err, lockedID)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	first, ok, err := claimNextJob(ctx, conn)
	if err != nil || !ok || first.ID != lockedID || first.MeetingID == second.MeetingID || string(first.FileData) != files[first.MeetingID] {
		t.Fatalf("claim after releasing row lock: job=%+v ok=%t err=%v; want ID %d", first, ok, err, lockedID)
	}
	var processing int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM processing_jobs WHERE status = 'processing'").Scan(&processing); err != nil || processing != 2 {
		t.Fatalf("processing jobs=%d err=%v; want 2", processing, err)
	}
	job, ok, err := claimNextJob(ctx, conn)
	if err != nil || ok || job.ID != 0 || job.MeetingID != 0 || job.FileData != nil {
		t.Fatalf("claim from empty queue: job=%+v ok=%t err=%v; want zero job, false, nil", job, ok, err)
	}
}

func TestJobTransitionsPostgres(t *testing.T) {
	ctx, conn, _ := setupTestPostgres(t)
	results := postgresJobResults{db: conn}
	firstID, err := createMeeting(ctx, conn, "alice", "first.txt", []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := createMeeting(ctx, conn, "alice", "second.txt", []byte("second"))
	if err != nil {
		t.Fatal(err)
	}

	checkMeeting := func(id int64, wantStatus, wantTranscript, wantSummary, wantError string) {
		t.Helper()
		var status, transcript, summary, message string
		err := conn.QueryRow(ctx, `
			SELECT j.status, coalesce(m.transcript, ''), coalesce(m.summary, ''), coalesce(j.error_message, '')
			FROM meetings AS m JOIN processing_jobs AS j ON j.meeting_id = m.id
			WHERE m.id = $1`, id).Scan(&status, &transcript, &summary, &message)
		if err != nil {
			t.Fatal(err)
		}
		if status != wantStatus || transcript != wantTranscript || summary != wantSummary || message != wantError {
			t.Fatalf("meeting %d: status=%q transcript=%q summary=%q error=%q; want %q %q %q %q",
				id, status, transcript, summary, message, wantStatus, wantTranscript, wantSummary, wantError)
		}
	}

	first, ok, err := claimNextJob(ctx, conn)
	if err != nil || !ok || first.MeetingID != firstID {
		t.Fatalf("claim first: job=%+v ok=%t err=%v", first, ok, err)
	}
	if err := results.saveTranscript(ctx, first.ID, secondID, "wrong meeting"); err == nil {
		t.Fatal("expected transcript write with mismatched meeting ID to fail")
	}
	if err := results.completeJob(ctx, first.ID); err == nil {
		t.Fatal("expected job completion before summary to fail")
	}
	checkMeeting(firstID, "processing", "", "", "")
	checkMeeting(secondID, "created", "", "", "")

	if err := results.saveTranscript(ctx, first.ID, first.MeetingID, "Подготовленный текст"); err != nil {
		t.Fatal(err)
	}
	checkMeeting(firstID, "transcribed", "Подготовленный текст", "", "")

	if _, err := conn.Exec(ctx, "ALTER TABLE meetings ADD CHECK (summary <> 'rejected')"); err != nil {
		t.Fatal(err)
	}
	if err := results.saveSummary(ctx, first.ID, firstID, "rejected"); err == nil {
		t.Fatal("expected summary constraint violation")
	}
	checkMeeting(firstID, "transcribed", "Подготовленный текст", "", "")
	if err := results.saveSummary(ctx, first.ID, firstID, "summary"); err != nil {
		t.Fatal(err)
	}
	checkMeeting(firstID, "summarized", "Подготовленный текст", "summary", "")
	if err := results.completeJob(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := results.failJob(ctx, first.ID, "late error"); err == nil {
		t.Fatal("expected failing a completed job to be rejected")
	}
	checkMeeting(firstID, "completed", "Подготовленный текст", "summary", "")

	second, ok, err := claimNextJob(ctx, conn)
	if err != nil || !ok || second.MeetingID != secondID {
		t.Fatalf("claim second: job=%+v ok=%t err=%v", second, ok, err)
	}
	if err := results.saveTranscript(ctx, second.ID, secondID, "partial result"); err != nil {
		t.Fatal(err)
	}
	if err := results.failJob(ctx, second.ID, "summary timed out"); err != nil {
		t.Fatal(err)
	}
	checkMeeting(secondID, "failed", "partial result", "", "summary timed out")
}

func TestProcessJobPostgres(t *testing.T) {
	ctx, conn, _ := setupTestPostgres(t)
	results := postgresJobResults{db: conn}
	llmErr := errors.New("test LLM failure")
	cases := []struct {
		name        string
		llm         LLMClient
		wantErr     error
		wantStatus  string
		wantSummary string
	}{
		{"success", mockLLMClient{}, nil, "completed", demoSummary},
		{"LLM failure", failingTestLLM{err: llmErr}, llmErr, "transcribed", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, err := createMeeting(ctx, conn, "alice", "meeting.txt", []byte("test audio"))
			if err != nil {
				t.Fatal(err)
			}
			job, ok, err := claimNextJob(ctx, conn)
			if err != nil || !ok || job.MeetingID != id {
				t.Fatalf("claim: meeting=%d ok=%t err=%v", job.MeetingID, ok, err)
			}
			err = processJob(ctx, results, mockSpeechClient{}, tc.llm, job)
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
			if status != tc.wantStatus || transcript != demoTranscript || summary != tc.wantSummary {
				t.Fatalf("status=%q transcript=%q summary=%q; want %q %q %q",
					status, transcript, summary, tc.wantStatus, demoTranscript, tc.wantSummary)
			}
		})
	}
}

type failingTestLLM struct {
	mockLLMClient
	err error
}

func (c failingTestLLM) Summarize(context.Context, string) (string, error) {
	return "", c.err
}
