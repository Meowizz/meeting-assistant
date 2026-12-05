package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/demo"
	"github.com/Meowizz/meeting-assistant/internal/worker"
	"github.com/jackc/pgx/v5/pgxpool"
)

func workerCommand(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("worker", flag.ContinueOnError)
	flags.SetOutput(stderr)
	workers := flags.Int("workers", 2, "maximum simultaneous jobs")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *workers < 1 || *workers > 64 {
		return errors.New("usage: worker [--workers 1..64]")
	}
	dsn := os.Getenv("DATABASE_URL")
	if strings.TrimSpace(dsn) == "" {
		return errors.New("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return errors.New("invalid database configuration")
	}
	defer pool.Close()
	startup, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = pool.Ping(startup)
	cancel()
	if err != nil {
		return errors.New("worker could not connect to PostgreSQL")
	}

	logger := slog.New(slog.NewTextHandler(stderr, nil))
	worker.Run(ctx, pool, demo.Speech{}, demo.LLM{}, *workers, 500*time.Millisecond, logger)
	return nil
}
