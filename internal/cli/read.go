package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/jackc/pgx/v5"
)

func readMeeting(ctx context.Context, dsn, userID, command string, args []string, out io.Writer, logger *slog.Logger) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: %s <meeting-id>", command)
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		return errors.New("meeting ID must be a positive integer")
	}
	if command == "get" {
		return showTranscript(ctx, dsn, userID, id, out, logger)
	}
	return showStatus(ctx, dsn, userID, id, out, logger)
}

func showTranscript(ctx context.Context, dsn, userID string, id int64, out io.Writer, logger *slog.Logger) error {
	conn, err := openUserDatabase(ctx, dsn, userID, logger)
	if err != nil {
		return err
	}
	transcript, err := repository.GetMeetingTranscript(ctx, conn, userID, id)
	_ = conn.Close(context.Background())
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("meeting not found")
	}
	if err != nil {
		return reportDatabaseError(logger, "read meeting transcript", err)
	}
	if transcript == nil {
		return errors.New("transcript is not available")
	}

	text := *transcript
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return writeOutput(ctx, out, func(out io.Writer) error {
		_, err := io.WriteString(out, text)
		return err
	})
}

func showStatus(ctx context.Context, dsn, userID string, id int64, out io.Writer, logger *slog.Logger) error {
	conn, err := openUserDatabase(ctx, dsn, userID, logger)
	if err != nil {
		return err
	}
	status, err := repository.GetMeetingStatus(ctx, conn, userID, id)
	_ = conn.Close(context.Background())
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("meeting not found")
	}
	if err != nil {
		return reportDatabaseError(logger, "read meeting status", err)
	}
	return writeOutput(ctx, out, func(out io.Writer) error {
		if _, err := fmt.Fprintf(out, "Meeting ID: %d\nStatus: %s\nCreated: %s\nUpdated: %s\n",
			status.MeetingID, status.Status, status.CreatedAt.UTC().Format(time.RFC3339Nano),
			status.UpdatedAt.UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
		if status.ErrorMessage == nil {
			return nil
		}
		_, err := fmt.Fprintln(out, "Error:", *status.ErrorMessage)
		return err
	})
}
