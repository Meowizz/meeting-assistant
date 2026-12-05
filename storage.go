package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func createMeeting(ctx context.Context, conn *pgx.Conn, userID, fileName string, fileData []byte) (int64, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("error open transaction %w", err)
	}
	defer tx.Rollback(context.Background())

	if err := ensureUser(ctx, tx, userID); err != nil {
		return 0, err
	}

	addMeetingQuery := `INSERT INTO meetings (user_id, file_name, file_data) VALUES ($1, $2, $3) RETURNING id`

	var meetingID int64

	err = tx.QueryRow(ctx, addMeetingQuery, userID, fileName, fileData).Scan(&meetingID)
	if err != nil {
		return 0, fmt.Errorf("error get messageID %w:", err)
	}

	addTaskQuery := `INSERT INTO processing_jobs (meeting_id) VALUES ($1)`

	_, err = tx.Exec(ctx, addTaskQuery, meetingID)

	if err != nil {
		return 0, fmt.Errorf("create task handler: %w", err)
	}

	err = tx.Commit(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to commit transaction %w", err)
	}

	return meetingID, nil

}

type claimedJob struct {
	ID        int64
	MeetingID int64
	FileData  []byte
}

type jobQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func claimNextJob(ctx context.Context, conn jobQuerier) (claimedJob, bool, error) {

	var job claimedJob
	query := `
		WITH candidate AS (
			SELECT id
			FROM processing_jobs
			WHERE status = 'created'
			ORDER BY id
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		),
		claimed AS (
			UPDATE processing_jobs AS j
			SET status = 'processing', updated_at = now()
			FROM candidate AS c
			WHERE j.id = c.id
			RETURNING j.id, j.meeting_id
		)
		SELECT c.id, c.meeting_id, m.file_data
		FROM claimed AS c
		JOIN meetings AS m ON m.id = c.meeting_id`
	err := conn.QueryRow(ctx, query).Scan(&job.ID, &job.MeetingID, &job.FileData)

	if err != nil && err != pgx.ErrNoRows {
		return job, false, fmt.Errorf("error proccessing sql query %w", err)
	}

	if err == pgx.ErrNoRows {
		return job, false, nil
	}

	return job, true, nil
}

// A pgx connection and a pgxpool pool both implement this interface.
type jobExecutor interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

type postgresJobResults struct {
	db jobExecutor
}

func (r postgresJobResults) exec(ctx context.Context, statement string, args ...any) (pgconn.CommandTag, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return r.db.Exec(ctx, statement, args...)
}

func (r postgresJobResults) saveTranscript(ctx context.Context, jobID, meetingID int64, transcript string) error {
	const query = `
		WITH transitioned AS (
			UPDATE processing_jobs
			SET status = 'transcribed', updated_at = now()
			WHERE id = $1 AND meeting_id = $2 AND status = 'processing'
			RETURNING meeting_id
		)
		UPDATE meetings AS m
		SET transcript = $3
		FROM transitioned AS t
		WHERE m.id = t.meeting_id`
	result, err := r.exec(ctx, query, jobID, meetingID, transcript)
	if err != nil {
		return fmt.Errorf("save transcript: %w", err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("save transcript: job %d for meeting %d is not processing", jobID, meetingID)
	}
	return nil
}

func (r postgresJobResults) saveSummary(ctx context.Context, jobID, meetingID int64, summary string) error {
	const query = `
		WITH transitioned AS (
			UPDATE processing_jobs
			SET status = 'summarized', updated_at = now()
			WHERE id = $1 AND meeting_id = $2 AND status = 'transcribed'
			RETURNING meeting_id
		)
		UPDATE meetings AS m
		SET summary = $3
		FROM transitioned AS t
		WHERE m.id = t.meeting_id`
	result, err := r.exec(ctx, query, jobID, meetingID, summary)
	if err != nil {
		return fmt.Errorf("save summary: %w", err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("save summary: job %d for meeting %d is not transcribed", jobID, meetingID)
	}
	return nil
}

func (r postgresJobResults) completeJob(ctx context.Context, jobID int64) error {
	const query = `
		UPDATE processing_jobs
		SET status = 'completed', updated_at = now()
		WHERE id = $1 AND status = 'summarized'`
	result, err := r.exec(ctx, query, jobID)
	if err != nil {
		return fmt.Errorf("complete job: %w", err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("complete job: job %d is not summarized", jobID)
	}
	return nil
}

func (r postgresJobResults) failJob(ctx context.Context, jobID int64, message string) error {
	const query = `
		UPDATE processing_jobs
		SET status = 'failed', error_message = $2, updated_at = now()
		WHERE id = $1 AND status IN ('processing', 'transcribed', 'summarized')`
	result, err := r.exec(ctx, query, jobID, message)
	if err != nil {
		return fmt.Errorf("fail job: %w", err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("fail job: job %d is not in an active status", jobID)
	}
	return nil
}

func ensureUser(ctx context.Context, db jobExecutor, userID string) error {
	_, err := db.Exec(ctx, "INSERT INTO users (id) VALUES ($1) ON CONFLICT (id) DO NOTHING", userID)
	if err != nil {
		return fmt.Errorf("register user: %w", err)
	}
	return nil
}

type meetingStatus struct {
	MeetingID    int64
	Status       string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	ErrorMessage *string
}

func getMeetingStatus(ctx context.Context, conn jobQuerier, userID string, meetingID int64) (meetingStatus, error) {
	const query = `
		SELECT m.id, j.status, m.created_at, j.updated_at, j.error_message
		FROM meetings AS m JOIN processing_jobs AS j ON j.meeting_id = m.id
		WHERE m.user_id = $1 AND m.id = $2`
	var status meetingStatus
	err := conn.QueryRow(ctx, query, userID, meetingID).Scan(
		&status.MeetingID, &status.Status, &status.CreatedAt, &status.UpdatedAt, &status.ErrorMessage)
	return status, err
}
