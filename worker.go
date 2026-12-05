package main

import (
	"context"
	"fmt"
	"time"
)

type SpeechClient interface {
	Transcribe(ctx context.Context, fileData []byte) (string, error)
}

const speechTimeout = 10 * time.Second
const summaryTimeout = 10 * time.Second

type mockSpeechClient struct{}

func (mockSpeechClient) Transcribe(ctx context.Context, _ []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return demoTranscript, nil
}

type jobResults interface {
	saveTranscript(ctx context.Context, jobID, meetingID int64, transcript string) error
	saveSummary(ctx context.Context, jobID, meetingID int64, summary string) error
	completeJob(ctx context.Context, jobID int64) error
}

func processJob(ctx context.Context, results jobResults, speech SpeechClient, llm LLMClient, job claimedJob) error {
	speechCtx, cancelSpeech := context.WithTimeout(ctx, speechTimeout)
	transcript, err := speech.Transcribe(speechCtx, job.FileData)
	cancelSpeech()
	if err != nil {
		return fmt.Errorf("%w: %w", errSpeech, err)
	}
	if err := results.saveTranscript(ctx, job.ID, job.MeetingID, transcript); err != nil {
		return err
	}

	summaryCtx, cancelSummary := context.WithTimeout(ctx, summaryTimeout)
	summary, err := llm.Summarize(summaryCtx, transcript)
	cancelSummary()
	if err != nil {
		return fmt.Errorf("%w: %w", errSummary, err)
	}
	if err := results.saveSummary(ctx, job.ID, job.MeetingID, summary); err != nil {
		return err
	}
	return results.completeJob(ctx, job.ID)
}
