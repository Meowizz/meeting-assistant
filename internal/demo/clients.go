// Package demo предоставляет тестовые клиенты speech и LLM для локального запуска.
package demo

import (
	"bytes"
	"context"
	"fmt"
	"strings"
)

// Transcript — подготовленная транскрипция успешного сценария.
const Transcript = "На встрече решили, что Анна готовит отчёт к пятнице, а Борис проверяет цифры."

// Summary — подготовленная выжимка для Transcript.
const Summary = "Анна подготовит отчёт к пятнице. Борис проверит цифры."

// LLM — тестовый клиент для подготовки выжимки и ответов по материалам встречи.
type LLM struct{}

// Summarize возвращает выжимку для Transcript и сообщает об ошибке для другого текста.
func (LLM) Summarize(ctx context.Context, transcript string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if transcript != Transcript {
		return "", fmt.Errorf("mock LLM expects the demo transcript")
	}
	return Summary, nil
}

// Answer возвращает подготовленный ответ, когда материалы содержат Transcript
// и вопрос совпадает с демонстрационным.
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

// Speech — тестовый клиент распознавания речи.
type Speech struct{}

// Transcribe возвращает подготовленную транскрипцию.
// Маркер demo:summary-error выбирает текст для демонстрации отказа LLM.
func (Speech) Transcribe(ctx context.Context, file []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if bytes.Equal(bytes.TrimSpace(file), []byte("demo:summary-error")) {
		return "Обсудили перенос встречи на четверг.", nil
	}
	return Transcript, nil
}
