package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadMeetingFile(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name      string
		data      []byte
		wantError string
	}{
		{"meeting.TXT", []byte("Привет"), ""},
		{"meeting.exe", []byte("text"), "unsupported meeting file format"},
		{"binary.txt", []byte{0xff}, "must contain UTF-8"},
		{"nul.txt", []byte{0}, "must contain UTF-8"},
		{"limit.txt", bytes.Repeat([]byte("x"), maxMeetingFileSize), ""},
		{"oversize.txt", bytes.Repeat([]byte("x"), maxMeetingFileSize+1), "exceeds 10 MiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.name)
			if err := os.WriteFile(path, tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			data, err := readMeetingFile(path)
			if tc.wantError == "" {
				if err != nil || !bytes.Equal(data, tc.data) {
					t.Fatalf("read returned %d bytes and %v", len(data), err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) || data != nil {
				t.Fatalf("read returned %d bytes and %v, want %q", len(data), err, tc.wantError)
			}
		})
	}
}
