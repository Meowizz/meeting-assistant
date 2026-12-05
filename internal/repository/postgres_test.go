package repository

import (
	"context"
	"testing"

	"github.com/Meowizz/meeting-assistant/internal/testdb"
	"github.com/jackc/pgx/v5"
)

func TestClaimNextJobPostgres(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	secondConn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer secondConn.Close(context.Background())

	files := make(map[int64]string)
	for _, data := range []string{"first meeting", "second meeting"} {
		id, err := CreateMeeting(ctx, conn, "alice", "meeting.txt", []byte(data))
		if err != nil {
			t.Fatal(err)
		}
		files[id] = data
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	var lockedID int64
	if err := tx.QueryRow(ctx, "SELECT id FROM processing_jobs ORDER BY id LIMIT 1 FOR UPDATE").Scan(&lockedID); err != nil {
		t.Fatal(err)
	}
	second, ok, err := ClaimNextJob(ctx, secondConn)
	if err != nil || !ok || second.ID <= lockedID || string(second.FileData) != files[second.MeetingID] {
		t.Fatalf("claim with oldest row locked: job=%+v ok=%t err=%v; locked ID=%d", second, ok, err, lockedID)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	first, ok, err := ClaimNextJob(ctx, conn)
	if err != nil || !ok || first.ID != lockedID || first.MeetingID == second.MeetingID || string(first.FileData) != files[first.MeetingID] {
		t.Fatalf("claim after releasing row lock: job=%+v ok=%t err=%v; want ID %d", first, ok, err, lockedID)
	}
	var processing int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM processing_jobs WHERE status = 'processing'").Scan(&processing); err != nil || processing != 2 {
		t.Fatalf("processing jobs=%d err=%v; want 2", processing, err)
	}
	job, ok, err := ClaimNextJob(ctx, conn)
	if err != nil || ok || job.ID != 0 || job.MeetingID != 0 || job.FileData != nil {
		t.Fatalf("claim from empty queue: job=%+v ok=%t err=%v; want zero job, false, nil", job, ok, err)
	}
}

func TestJobTransitionsPostgres(t *testing.T) {
	ctx, conn, _ := testdb.Setup(t)
	results := NewJobResults(conn)
	firstID, err := CreateMeeting(ctx, conn, "alice", "first.txt", []byte("first"))
	if err != nil {
		t.Fatal(err)
	}
	secondID, err := CreateMeeting(ctx, conn, "alice", "second.txt", []byte("second"))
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

	first, ok, err := ClaimNextJob(ctx, conn)
	if err != nil || !ok || first.MeetingID != firstID {
		t.Fatalf("claim first: job=%+v ok=%t err=%v", first, ok, err)
	}
	if err := results.SaveTranscript(ctx, first.ID, secondID, "wrong meeting"); err == nil {
		t.Fatal("expected transcript write with mismatched meeting ID to fail")
	}
	if err := results.CompleteJob(ctx, first.ID); err == nil {
		t.Fatal("expected job completion before summary to fail")
	}
	checkMeeting(firstID, "processing", "", "", "")
	checkMeeting(secondID, "created", "", "", "")

	if err := results.SaveTranscript(ctx, first.ID, first.MeetingID, "Подготовленный текст"); err != nil {
		t.Fatal(err)
	}
	checkMeeting(firstID, "transcribed", "Подготовленный текст", "", "")

	if _, err := conn.Exec(ctx, "ALTER TABLE meetings ADD CHECK (summary <> 'rejected')"); err != nil {
		t.Fatal(err)
	}
	if err := results.SaveSummary(ctx, first.ID, firstID, "rejected"); err == nil {
		t.Fatal("expected summary constraint violation")
	}
	checkMeeting(firstID, "transcribed", "Подготовленный текст", "", "")
	if err := results.SaveSummary(ctx, first.ID, firstID, "summary"); err != nil {
		t.Fatal(err)
	}
	checkMeeting(firstID, "summarized", "Подготовленный текст", "summary", "")
	if err := results.CompleteJob(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := results.FailJob(ctx, first.ID, "late error"); err == nil {
		t.Fatal("expected failing a completed job to be rejected")
	}
	checkMeeting(firstID, "completed", "Подготовленный текст", "summary", "")

	second, ok, err := ClaimNextJob(ctx, conn)
	if err != nil || !ok || second.MeetingID != secondID {
		t.Fatalf("claim second: job=%+v ok=%t err=%v", second, ok, err)
	}
	if err := results.SaveTranscript(ctx, second.ID, secondID, "partial result"); err != nil {
		t.Fatal(err)
	}
	if err := results.FailJob(ctx, second.ID, "summary timed out"); err != nil {
		t.Fatal(err)
	}
	checkMeeting(secondID, "failed", "partial result", "", "summary timed out")
}
