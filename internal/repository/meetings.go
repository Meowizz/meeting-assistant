package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type CreatedMeeting struct {
	MeetingID   int64
	JobID       int64
	UserCreated bool
}

func rollbackTx(ctx context.Context, tx pgx.Tx) {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = tx.Rollback(rollbackCtx)
}

func CreateMeeting(ctx context.Context, conn *pgx.Conn, userID, fileName string, fileData []byte) (CreatedMeeting, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return CreatedMeeting{}, fmt.Errorf("begin meeting transaction: %w", err)
	}
	defer rollbackTx(ctx, tx)

	var created CreatedMeeting
	created.UserCreated, err = EnsureUser(ctx, tx, userID)
	if err != nil {
		return CreatedMeeting{}, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO meetings (user_id, file_name, file_data)
		VALUES ($1, $2, $3) RETURNING id`, userID, fileName, fileData).Scan(&created.MeetingID)
	if err != nil {
		return CreatedMeeting{}, fmt.Errorf("insert meeting: %w", err)
	}
	err = tx.QueryRow(ctx, `INSERT INTO processing_jobs (meeting_id) VALUES ($1) RETURNING id`,
		created.MeetingID).Scan(&created.JobID)
	if err != nil {
		return CreatedMeeting{}, fmt.Errorf("insert processing job: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return CreatedMeeting{}, fmt.Errorf("commit meeting transaction: %w", err)
	}
	return created, nil
}

type jobQuerier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func EnsureUser(ctx context.Context, db jobExecutor, userID string) (bool, error) {
	result, err := db.Exec(ctx, "INSERT INTO users (id) VALUES ($1) ON CONFLICT (id) DO NOTHING", userID)
	if err != nil {
		return false, fmt.Errorf("register user: %w", err)
	}
	return result.RowsAffected() == 1, nil
}

type MeetingStatus struct {
	MeetingID    int64
	Status       string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	ErrorMessage *string
}

func GetMeetingStatus(ctx context.Context, conn jobQuerier, userID string, meetingID int64) (MeetingStatus, error) {
	const query = `
		SELECT m.id, j.status, m.created_at, j.updated_at, j.error_message
		FROM meetings AS m JOIN processing_jobs AS j ON j.meeting_id = m.id
		WHERE m.user_id = $1 AND m.id = $2`
	var status MeetingStatus
	err := conn.QueryRow(ctx, query, userID, meetingID).Scan(
		&status.MeetingID, &status.Status, &status.CreatedAt, &status.UpdatedAt, &status.ErrorMessage)
	return status, err
}

func GetMeetingTranscript(ctx context.Context, conn jobQuerier, userID string, meetingID int64) (*string, error) {
	const query = `
		SELECT transcript
		FROM meetings
		WHERE user_id = $1 AND id = $2`
	var transcript *string
	err := conn.QueryRow(ctx, query, userID, meetingID).Scan(&transcript)
	return transcript, err
}

func GetMeetingMaterials(ctx context.Context, conn *pgx.Conn, userID string, meetingID int64) (transcript, summary *string, err error) {
	err = conn.QueryRow(ctx, `
		SELECT transcript, summary
		FROM meetings
		WHERE user_id = $1 AND id = $2`, userID, meetingID).Scan(&transcript, &summary)
	return transcript, summary, err
}
