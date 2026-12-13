// Package worker обрабатывает очередь встреч с ограничением параллелизма,
// таймаутами внешних вызовов и финализацией задач при остановке.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	errSpeech  = errors.New("speech recognition failed")
	errSummary = errors.New("summarization failed")
)

// Run запускает workers обработчиков. При пустой очереди они ждут idleDelay
// перед следующей попыткой захвата.
// После отмены ctx Run дожидается возврата обработчиков, включая попытки
// записать финальный статус активных задач. Пул закрывает вызывающая сторона.
func Run(ctx context.Context, pool *pgxpool.Pool, speech SpeechClient, llm LLMClient, workers int, idleDelay time.Duration, logger *slog.Logger) {
	results := repository.NewJobResults(pool)
	logger.Info("worker started", "workers", workers)
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() {
			defer group.Done()
			for ctx.Err() == nil {
				claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				job, ok, err := repository.ClaimNextJob(claimCtx, pool)
				cancel()
				if err != nil {
					if stopErr := ctx.Err(); stopErr != nil && errors.Is(err, stopErr) {
						return
					}
					logDatabaseError(logger, "claim job", err)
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

func handleClaimedJob(ctx context.Context, results jobStore, speech SpeechClient, llm LLMClient, job repository.ClaimedJob, logger *slog.Logger) {
	logger = logger.With("meeting_id", job.MeetingID, "job_id", job.ID)
	logger.Info("job claimed", "status", "processing")
	err := processJob(ctx, results, speech, llm, job, logger)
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
	if errors.Is(err, errSpeech) || errors.Is(err, errSummary) {
		logger.Warn("provider request failed", "reason", message)
	}
	if err := recordJobFailure(ctx, results, job.ID, message, logger); err != nil {
		logDatabaseError(logger, "record job failure", err)
	}
}

func logDatabaseError(logger *slog.Logger, operation string, err error) {
	var pgErr *pgconn.PgError
	reason := "request failed"
	switch {
	case errors.As(err, &pgErr):
		logger = logger.With("sqlstate", pgErr.Code)
		reason = "PostgreSQL error"
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.Is(err, context.DeadlineExceeded), pgconn.Timeout(err):
		reason = "timeout"
	case repository.IsTemporaryConnectionError(err):
		reason = "connection unavailable"
	}
	logger.Error("database operation failed", "operation", operation, "reason", reason)
}
