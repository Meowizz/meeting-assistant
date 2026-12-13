package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Meowizz/meeting-assistant/internal/repository"
)

const maxMeetingFileSize = 10 * 1024 * 1024

func readMeetingFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("meeting file not found")
	}
	if err != nil {
		return nil, fmt.Errorf("read meeting file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("meeting file must be a regular file")
	}
	if !strings.EqualFold(filepath.Ext(path), ".txt") {
		return nil, errors.New("unsupported meeting file format: use .txt")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open meeting file: %w", err)
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, fmt.Errorf("inspect meeting file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("meeting file must be a regular file")
	}
	if info.Size() > maxMeetingFileSize {
		return nil, errors.New("meeting file exceeds 10 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxMeetingFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read meeting file: %w", err)
	}
	if len(data) > maxMeetingFileSize {
		return nil, errors.New("meeting file exceeds 10 MiB")
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, errors.New("meeting file must contain UTF-8 text")
	}
	return data, nil
}

func loadMeeting(ctx context.Context, dsn, userID, path string, stdout io.Writer, logger *slog.Logger) error {
	fileData, err := readMeetingFile(path)
	if err != nil {
		return err
	}

	pgxCon, err := openDatabase(ctx, dsn, logger)
	if err != nil {
		return err
	}
	created, err := repository.CreateMeeting(ctx, pgxCon, userID, filepath.Base(path), fileData)
	_ = pgxCon.Close(context.Background())
	if err != nil {
		return reportDatabaseError(logger, "save meeting", err)
	}
	if created.UserCreated {
		logger.Info("user registered")
	}
	logger = logger.With("meeting_id", created.MeetingID, "job_id", created.JobID)
	logger.Info("file uploaded", "bytes", len(fileData))
	logger.Info("job created", "status", "created")
	if err := writeOutput(ctx, stdout, func(out io.Writer) error {
		_, err := fmt.Fprintln(out, "Meeting ID is", created.MeetingID)
		return err
	}); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("meeting %d already created and queued; could not write ID to stdout: %w", created.MeetingID, ctx.Err())
		}
		return fmt.Errorf("meeting %d already created and queued; could not write ID to stdout", created.MeetingID)
	}
	return nil
}
