package worker

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/jackc/pgx/v5/pgconn"
)

type jobStore interface {
	jobResults
	FailJob(ctx context.Context, jobID int64, message string) error
}

func recordJobFailure(ctx context.Context, results jobStore, jobID int64, message string, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 12*time.Second)
	defer cancel()

	for attempt := 1; ; attempt++ {
		err := results.FailJob(ctx, jobID, message)
		switch {
		case err == nil:
			logger.Warn("job status changed", "status", "failed", "reason", message)
			return nil
		case errors.Is(err, repository.ErrJobNotActive):
			logger.Info("job failure transition skipped", "reason", "job no longer active")
			return nil
		case attempt == 3 || !retryableFailureWrite(err):
			return err
		}

		logger.Warn("retrying job failure write", "attempt", attempt+1)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func retryableFailureWrite(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return repository.IsTemporaryConnectionError(err) ||
			pgErr.Code == "40001" || pgErr.Code == "40P01" || pgErr.Code == "55P03"
	}
	return repository.IsTemporaryConnectionError(err)
}
