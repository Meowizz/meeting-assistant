package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Meowizz/meeting-assistant/internal/config"
)

func run(args []string, stdout, stderr io.Writer) int {
	return Run(context.Background(), args, stdout, stderr)
}

func TestRunLoad(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	dir := t.TempDir()
	file := filepath.Join(dir, "meeting.txt")
	if err := os.WriteFile(file, []byte("Тестовая встреча\n"), 0600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")

	tests := []struct {
		name      string
		args      []string
		wantError string
	}{
		{"missing database URL", []string{"--user-id", "alice", "load", file}, "DATABASE_URL is required"},
		{"missing user", []string{"load", file}, "zero values userID"},
		{"blank user", []string{"--user-id", " ", "load", file}, "zero values userID"},
		{"missing command", []string{"--user-id", "alice"}, "missing command. Available commands: load, list, status, get, find, chat, worker"},
		{"unknown command", []string{"--user-id", "alice", "unknown", file}, "unknown command. Available commands: load, list, status, get, find, chat, worker"},
		{"unknown command without arguments", []string{"unknown"}, "unknown command. Available commands:"},
		{"empty path", []string{"--user-id", "alice", "load", ""}, "usage: load <path>"},
		{"missing path", []string{"--user-id", "alice", "load"}, "usage: load <path>"},
		{"extra argument", []string{"--user-id", "alice", "load", file, "extra"}, "usage: load <path>"},
		{"missing file", []string{"--user-id", "alice", "load", missing}, "meeting file not found"},
		{"directory", []string{"--user-id", "alice", "load", dir}, "meeting file must be a regular file"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tt.args, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("exit code = 0; stdout = %q", stdout.String())
			}
			if !strings.Contains(stderr.String(), tt.wantError) {
				t.Errorf("stderr = %q, want %q", stderr.String(), tt.wantError)
			}
		})
	}
}

func TestClientConfiguration(t *testing.T) {
	for _, value := range []string{"", "mock"} {
		t.Setenv("SPEECH_PROVIDER", value)
		t.Setenv("LLM_PROVIDER", value)
		cfg := config.FromEnv(os.Getenv)
		speech, err := configuredSpeech(cfg.SpeechProvider)
		if err != nil {
			t.Fatal(err)
		}
		transcript, err := speech.Transcribe(context.Background(), []byte("demo"))
		if err != nil {
			t.Fatal(err)
		}
		llm, err := configuredLLM(cfg.LLMProvider)
		if err != nil {
			t.Fatal(err)
		}
		answer, err := llm.Answer(context.Background(), "Кто готовит отчёт?", transcript)
		if err != nil || answer != "Отчёт готовит Анна." {
			t.Fatalf("answer=%q err=%v", answer, err)
		}
	}

	t.Setenv("SPEECH_PROVIDER", "unknown")
	t.Setenv("LLM_PROVIDER", "unknown")
	for _, tc := range []struct {
		args    []string
		setting string
	}{
		{[]string{"worker"}, "SPEECH_PROVIDER"},
		{[]string{"--user-id", "alice", "chat", "--meeting", "1", "question"}, "LLM_PROVIDER"},
	} {
		var diag bytes.Buffer
		if code := run(tc.args, io.Discard, &diag); code != 1 || !strings.Contains(diag.String(), tc.setting) {
			t.Fatalf("%v: exit=%d stderr=%q", tc.args, code, diag.String())
		}
	}
}

func TestDatabaseErrorDoesNotExposeRawDetails(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	err := reportDatabaseError(logger, "connect", errors.New("password=private"))
	if strings.Contains(err.Error()+logs.String(), "private") || !strings.Contains(logs.String(), "operation=connect") {
		t.Fatalf("err=%v logs=%q", err, logs.String())
	}
}

func TestChatSkipsLLMForForeignMeeting(t *testing.T) {
	denied := errors.New("meeting not found")
	load := func(_ context.Context, user string, id int64) (*string, *string, error) {
		if user != "bob" || id != 7 {
			t.Fatalf("materials requested for %q, %d", user, id)
		}
		return nil, nil, denied
	}
	// No LLM is available on this path. A call would fail the test.
	answer, err := answerMeetingQuestion(context.Background(), 7, "bob", "question", load, nil, slog.Default())
	if !errors.Is(err, denied) || answer != "" {
		t.Fatalf("answer=%q err=%v", answer, err)
	}
}
