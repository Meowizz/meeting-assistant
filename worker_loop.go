package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errSpeech  = errors.New("speech recognition failed")
	errSummary = errors.New("summarization failed")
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
	runWorker(ctx, pool, mockSpeechClient{}, mockLLMClient{}, *workers, 500*time.Millisecond, logger)
	return nil
}

func runWorker(ctx context.Context, pool *pgxpool.Pool, speech SpeechClient, llm LLMClient, workers int, idleDelay time.Duration, logger *slog.Logger) {
	results := postgresJobResults{db: pool}
	logger.Info("worker started", "workers", workers)
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for ctx.Err() == nil {
				// Let an in-flight claim return its ID on shutdown so we can finalize it.
				claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				job, ok, err := claimNextJob(claimCtx, pool)
				cancel()
				if err != nil {
					logger.Error("could not claim job", "error", err.Error())
				} else if ok {
					handleClaimedJob(ctx, results, speech, llm, job, logger)
					continue
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(idleDelay):
				}
			}
		}()
	}
	group.Wait()
	logger.Info("worker stopped")
}

func handleClaimedJob(ctx context.Context, results postgresJobResults, speech SpeechClient, llm LLMClient, job claimedJob, logger *slog.Logger) {
	logger = logger.With("meeting_id", job.MeetingID, "job_id", job.ID)
	logger.Info("job claimed", "status", "processing")
	err := processJob(ctx, results, speech, llm, job)
	if err == nil {
		logger.Info("job finished", "status", "completed")
		return
	}

	// Provider errors may include request content. Persist only the stage and reason.
	message := "database operation failed"
	switch {
	case errors.Is(err, errSpeech):
		message = errSpeech.Error()
	case errors.Is(err, errSummary):
		message = errSummary.Error()
	}
	switch {
	case errors.Is(err, context.Canceled):
		message += ": canceled"
	case errors.Is(err, context.DeadlineExceeded):
		message += ": timeout"
	}
	if err := results.failJob(context.WithoutCancel(ctx), job.ID, message); err != nil {
		logger.Error("could not record job failure", "cause", message, "error", err.Error())
		return
	}
	logger.Warn("job failed", "status", "failed", "reason", message)
}
