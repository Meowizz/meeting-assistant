package demo

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

const Transcript = "На встрече решили, что Анна готовит отчёт к пятнице, а Борис проверяет цифры."

const Summary = "Анна подготовит отчёт к пятнице. Борис проверит цифры."

type LLM struct{}

func (LLM) Summarize(ctx context.Context, transcript string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if transcript != Transcript {
		return "", fmt.Errorf("mock LLM expects the demo transcript")
	}
	return Summary, nil
}

func (LLM) Answer(ctx context.Context, question, materials string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.Contains(materials, Transcript) &&
		strings.EqualFold(strings.TrimSpace(question), "Кто готовит отчёт?") {
		return "Отчёт готовит Анна.", nil
	}
	return "Для этого вопроса нет подготовленного ответа.", nil
}

type Speech struct{}

func (Speech) Transcribe(ctx context.Context, file []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if bytes.Equal(bytes.TrimSpace(file), []byte("demo:summary-error")) {
		return "Обсудили перенос встречи на четверг.", nil
	}
	return Transcript, nil
}
