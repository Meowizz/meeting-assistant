package repository

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type MeetingListItem struct {
	ID        int64
	CreatedAt time.Time
	Status    string
	Summary   *string
	FileName  string
}

const MeetingPageSize = 64

func MeetingPage(ctx context.Context, conn *pgx.Conn, userID, phrase string, before *MeetingListItem) ([]MeetingListItem, error) {
	detail := "m.summary"
	filter := "m.user_id = @user"
	args := pgx.NamedArgs{"user": userID, "limit": MeetingPageSize}
	if phrase != "" {
		detail = "COALESCE(m.summary, LEFT(m.transcript, 200))"
		filter += " AND m.transcript ILIKE @pattern ESCAPE '!'"
		args["pattern"] = "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(phrase) + "%"
	}
	if before != nil {
		filter += " AND (m.created_at, m.id) < (@created, @id)"
		args["created"], args["id"] = before.CreatedAt, before.ID
	}
	rows, err := conn.Query(ctx, `SELECT m.id, m.created_at, j.status, `+detail+`, m.file_name
        FROM meetings AS m JOIN processing_jobs AS j ON j.meeting_id = m.id
        WHERE `+filter+` ORDER BY m.created_at DESC, m.id DESC LIMIT @limit`, args)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[MeetingListItem])
}
