package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errSpeech  = errors.New("speech recognition failed")
	errSummary = errors.New("summarization failed")
)

func Run(ctx context.Context, pool *pgxpool.Pool, speech SpeechClient, llm LLMClient, workers int, idleDelay time.Duration, logger *slog.Logger) {
	results := repository.NewJobResults(pool)
	logger.Info("worker started", "workers", workers)
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for ctx.Err() == nil {
				claimCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				job, ok, err := repository.ClaimNextJob(claimCtx, pool)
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

func handleClaimedJob(ctx context.Context, results repository.JobResults, speech SpeechClient, llm LLMClient, job repository.ClaimedJob, logger *slog.Logger) {
	logger = logger.With("meeting_id", job.MeetingID, "job_id", job.ID)
	logger.Info("job claimed", "status", "processing")
	err := processJob(ctx, results, speech, llm, job)
	if err == nil {
		logger.Info("job finished", "status", "completed")
		return
	}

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
	if err := results.FailJob(context.WithoutCancel(ctx), job.ID, message); err != nil {
		logger.Error("could not record job failure", "cause", message, "error", err.Error())
		return
	}
	logger.Warn("job failed", "status", "failed", "reason", message)
}
