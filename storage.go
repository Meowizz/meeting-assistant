package main

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

func createMeeting(ctx context.Context, conn *pgx.Conn, userID, fileName string, fileData []byte) (int64, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("error open transaction %w", err)
	}
	defer tx.Rollback(context.Background())

	addUserQuery := `INSERT INTO users (id) VALUES ($1) ON CONFLICT (id) DO NOTHING`

	_, err = tx.Exec(ctx, addUserQuery, userID)

	if err != nil {
		return 0, fmt.Errorf("error add user %w", err)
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
