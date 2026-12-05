package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
		{"missing command", []string{"--user-id", "alice"}, "not enought params"},
		{"unknown command", []string{"--user-id", "alice", "unknown", file}, "error in parametrs"},
		{"missing path", []string{"--user-id", "alice", "load"}, "not enought params"},
		{"extra argument", []string{"--user-id", "alice", "load", file, "extra"}, "not enought params"},
		{"missing file", []string{"--user-id", "alice", "load", missing}, "error read file"},
		{"directory", []string{"--user-id", "alice", "load", dir}, "error read file"},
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
