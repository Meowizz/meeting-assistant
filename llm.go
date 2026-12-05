package main

import (
	"context"
	"fmt"
	"strings"
)

const demoTranscript = "На встрече решили, что Анна готовит отчёт к пятнице, а Борис проверяет цифры."
const demoSummary = "Анна подготовит отчёт к пятнице. Борис проверит цифры."

type LLMClient interface {
	Summarize(ctx context.Context, transcript string) (string, error)
	Answer(ctx context.Context, question, materials string) (string, error)
}

type mockLLMClient struct{}

func (mockLLMClient) Summarize(ctx context.Context, transcript string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if transcript != demoTranscript {
		return "", fmt.Errorf("mock LLM expects the demo transcript")
	}
	return demoSummary, nil
}

func (mockLLMClient) Answer(ctx context.Context, question, materials string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.Contains(materials, demoTranscript) &&
		strings.EqualFold(strings.TrimSpace(question), "Кто готовит отчёт?") {
		return "Отчёт готовит Анна.", nil
	}
	return "Для этого вопроса нет подготовленного ответа.", nil
}
