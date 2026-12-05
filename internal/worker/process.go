package worker

import (
	"context"
	"fmt"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
)

type SpeechClient interface {
	Transcribe(ctx context.Context, fileData []byte) (string, error)
}

const speechTimeout = 10 * time.Second
const summaryTimeout = 10 * time.Second

type LLMClient interface {
	Summarize(ctx context.Context, transcript string) (string, error)
	Answer(ctx context.Context, question, materials string) (string, error)
}

type jobResults interface {
	SaveTranscript(ctx context.Context, jobID, meetingID int64, transcript string) error
	SaveSummary(ctx context.Context, jobID, meetingID int64, summary string) error
	CompleteJob(ctx context.Context, jobID int64) error
}

func processJob(ctx context.Context, results jobResults, speech SpeechClient, llm LLMClient, job repository.ClaimedJob) error {
	speechCtx, cancelSpeech := context.WithTimeout(ctx, speechTimeout)
	transcript, err := speech.Transcribe(speechCtx, job.FileData)
	cancelSpeech()
	if err != nil {
		return fmt.Errorf("%w: %w", errSpeech, err)
	}
	if err := results.SaveTranscript(ctx, job.ID, job.MeetingID, transcript); err != nil {
		return err
	}

	summaryCtx, cancelSummary := context.WithTimeout(ctx, summaryTimeout)
	summary, err := llm.Summarize(summaryCtx, transcript)
	cancelSummary()
	if err != nil {
		return fmt.Errorf("%w: %w", errSummary, err)
	}
	if err := results.SaveSummary(ctx, job.ID, job.MeetingID, summary); err != nil {
		return err
	}
	return results.CompleteJob(ctx, job.ID)
}
