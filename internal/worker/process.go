package worker

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
)

// SpeechClient преобразует содержимое файла встречи в текст.
// Реализация должна учитывать отмену ctx и поддерживать параллельные вызовы.
type SpeechClient interface {
	Transcribe(ctx context.Context, fileData []byte) (string, error)
}

const speechTimeout = 10 * time.Second
const summaryTimeout = 10 * time.Second

// LLMClient готовит выжимку и отвечает на вопросы по переданным материалам.
// Реализация должна учитывать отмену ctx и поддерживать параллельные вызовы.
type LLMClient interface {
	Summarize(ctx context.Context, transcript string) (string, error)
	Answer(ctx context.Context, question, materials string) (string, error)
}

type jobResults interface {
	SaveTranscript(ctx context.Context, jobID, meetingID int64, transcript string) error
	SaveSummary(ctx context.Context, jobID, meetingID int64, summary string) error
	CompleteJob(ctx context.Context, jobID int64) error
}

func processJob(ctx context.Context, results jobResults, speech SpeechClient, llm LLMClient, job repository.ClaimedJob, logger *slog.Logger) error {
	logger.Info("calling speech", "operation", "transcribe")
	speechCtx, cancelSpeech := context.WithTimeout(ctx, speechTimeout)
	transcript, err := speech.Transcribe(speechCtx, job.FileData)
	cancelSpeech()
	if err != nil {
		return fmt.Errorf("%w: %w", errSpeech, err)
	}
	if err := results.SaveTranscript(ctx, job.ID, job.MeetingID, transcript); err != nil {
		logDatabaseError(logger, "save transcript", err)
		return err
	}

	logger.Info("job status changed", "status", "transcribed")
	logger.Info("calling LLM", "operation", "summarize")
	summaryCtx, cancelSummary := context.WithTimeout(ctx, summaryTimeout)
	summary, err := llm.Summarize(summaryCtx, transcript)
	cancelSummary()
	if err != nil {
		return fmt.Errorf("%w: %w", errSummary, err)
	}
	if err := results.SaveSummary(ctx, job.ID, job.MeetingID, summary); err != nil {
		logDatabaseError(logger, "save summary", err)
		return err
	}
	logger.Info("job status changed", "status", "summarized")
	if err := results.CompleteJob(ctx, job.ID); err != nil {
		logDatabaseError(logger, "complete job", err)
		return err
	}
	return nil
}
