package repository

import (
	"context"
	"errors"
	"testing"

	"github.com/Meowizz/meeting-assistant/internal/testdb"
	"github.com/jackc/pgx/v5"
)

type cancelAfterSelect struct{ cancel context.CancelFunc }

func (cancelAfterSelect) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (tr cancelAfterSelect) TraceQueryEnd(_ context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	if data.Err == nil && data.CommandTag.Select() && data.CommandTag.RowsAffected() == 1 {
		tr.cancel()
	}
}

func TestCanceledClaimRollsBackAfterReadingJob(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	created, err := CreateMeeting(ctx, conn, "alice", "meeting.txt", []byte("demo"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	claimCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cfg.Tracer = cancelAfterSelect{cancel}
	claimConn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer claimConn.Close(context.Background())

	_, ok, err := ClaimNextJob(claimCtx, claimConn)
	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted claim: ok=%v err=%v, want cancellation", ok, err)
	}
	job, ok, err := ClaimNextJob(ctx, conn)
	if err != nil || !ok || job.ID != created.JobID {
		t.Fatalf("claim after rollback: job=%d ok=%v err=%v, want %d", job.ID, ok, err, created.JobID)
	}
}

func TestClaimNextJobPostgres(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	secondConn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer secondConn.Close(context.Background())

	files := make(map[int64]string)
	for _, data := range []string{"first meeting", "second meeting"} {
		idCreated, err := CreateMeeting(ctx, conn, "alice", "meeting.txt", []byte(data))
		id := idCreated.MeetingID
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

type testBeginFunc func(context.Context) (pgx.Tx, error)

func (begin testBeginFunc) Begin(ctx context.Context) (pgx.Tx, error) {
	return begin(ctx)
}

func TestClaimTimestampAfterConcurrentLoad(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	loader, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer loader.Close(context.Background())

	// Commit a load after the claim transaction starts and before it reads the queue.
	db := testBeginFunc(func(ctx context.Context) (pgx.Tx, error) {
		tx, err := conn.Begin(ctx)
		if err != nil {
			return nil, err
		}
		if _, err := CreateMeeting(ctx, loader, "alice", "meeting.txt", []byte("demo")); err != nil {
			_ = tx.Rollback(ctx)
			return nil, err
		}
		return tx, nil
	})
	job, ok, err := ClaimNextJob(ctx, db)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	status, err := GetMeetingStatus(ctx, loader, "alice", job.MeetingID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Status != "processing" || status.UpdatedAt.Before(status.CreatedAt) {
		t.Fatalf("status=%s created=%s updated=%s, want processing with updated >= created",
			status.Status, status.CreatedAt, status.UpdatedAt)
	}
}

func TestJobTransitionsPostgres(t *testing.T) {
	ctx, conn, _ := testdb.Setup(t)
	results := NewJobResults(conn)
	firstIDCreated, err := CreateMeeting(ctx, conn, "alice", "first.txt", []byte("first"))
	firstID := firstIDCreated.MeetingID
	if err != nil {
		t.Fatal(err)
	}
	secondIDCreated, err := CreateMeeting(ctx, conn, "alice", "second.txt", []byte("second"))
	secondID := secondIDCreated.MeetingID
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
