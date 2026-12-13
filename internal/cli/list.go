package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/jackc/pgx/v5"
)

func printMeetingPages(ctx context.Context, dsn, userID, phrase string, out io.Writer, logger *slog.Logger) error {
	empty, label := "No meetings", "Summary:"
	if phrase != "" {
		empty, label = "No matching meetings", "Details:"
	}
	out, release, err := interruptibleOutput(ctx, out)
	if err != nil {
		return err
	}
	defer release()
	var before *repository.MeetingListItem
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := readMeetingPage(ctx, dsn, userID, phrase, before, logger)
		if err != nil {
			return err
		}
		if len(page) == 0 && before != nil {
			return nil
		}
		if err := writeMeetingList(out, page, empty, label); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if len(page) < repository.MeetingPageSize {
			return ctx.Err()
		}
		last := page[len(page)-1]
		before = &last
	}
}

func readMeetingPage(ctx context.Context, dsn, userID, phrase string, before *repository.MeetingListItem, logger *slog.Logger) ([]repository.MeetingListItem, error) {
	var conn *pgx.Conn
	var err error
	if before == nil {
		conn, err = openUserDatabase(ctx, dsn, userID, logger)
	} else {
		conn, err = openDatabase(ctx, dsn, logger)
	}
	if err != nil {
		return nil, err
	}
	defer conn.Close(context.Background())
	page, err := repository.MeetingPage(ctx, conn, userID, phrase, before)
	if err != nil {
		return nil, reportDatabaseError(logger, "read meeting page", err)
	}
	return page, nil
}

func writeMeetingList(out io.Writer, meetings []repository.MeetingListItem, emptyMessage, detailLabel string) error {
	if len(meetings) == 0 {
		_, err := fmt.Fprintln(out, emptyMessage)
		return err
	}
	for _, meeting := range meetings {
		if _, err := fmt.Fprintf(out, "Meeting ID: %d | Created: %s | Status: %s\n",
			meeting.ID, meeting.CreatedAt.UTC().Format(time.RFC3339Nano), meeting.Status); err != nil {
			return err
		}
		label, detail := "File:", meeting.FileName
		if meeting.Summary != nil {
			label, detail = detailLabel, *meeting.Summary
		}
		if _, err := fmt.Fprintln(out, label, detail); err != nil {
			return err
		}
	}
	return nil
}
