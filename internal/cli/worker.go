package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/config"
	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/Meowizz/meeting-assistant/internal/worker"
	"github.com/jackc/pgx/v5/pgxpool"
)

func workerCommand(ctx context.Context, cfg config.Config, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("worker", flag.ContinueOnError)
	flags.SetOutput(stderr)
	workers := flags.Int("workers", 2, "maximum simultaneous jobs")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *workers < 1 || *workers > 64 {
		return errors.New("usage: worker [--workers 1..64]")
	}
	speech, err := configuredSpeech(cfg.SpeechProvider)
	if err != nil {
		return err
	}
	llm, err := configuredLLM(cfg.LLMProvider)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer pool.Close()
	if err := waitForDatabase(ctx, pool.Ping, 500*time.Millisecond, logger); err != nil {
		return reportDatabaseError(logger, "connect worker to PostgreSQL", err)
	}

	worker.Run(ctx, pool, speech, llm, *workers, 500*time.Millisecond, logger)
	return nil
}

func waitForDatabase(ctx context.Context, ping func(context.Context) error, retryDelay time.Duration, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
		err := ping(pingCtx)
		cancelPing()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil || attempt == 3 || !repository.IsTemporaryConnectionError(err) {
			return err
		}

		logger.Warn("retrying PostgreSQL startup check", "attempt", attempt+1, "reason", failureKind(err))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(retryDelay):
		}
	}
}
