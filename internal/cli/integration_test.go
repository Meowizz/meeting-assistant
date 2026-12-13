package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/demo"
	"github.com/Meowizz/meeting-assistant/internal/testdb"
)

func TestLoadPostgres(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	t.Setenv("DATABASE_URL", dsn)
	sample := []byte("Тестовая встреча\n")
	path := filepath.Join(t.TempDir(), "meeting.txt")
	if err := os.WriteFile(path, sample, 0600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	for i := range 2 {
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"--user-id", "alice", "load", path}, &stdout, &stderr); code != 0 {
			t.Fatalf("load failed with code %d: %s", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "file uploaded") ||
			!strings.Contains(stderr.String(), "job_id=") ||
			!strings.Contains(stderr.String(), "status=created") ||
			strings.Contains(stderr.String(), "user registered") != (i == 0) {
			t.Fatalf("unexpected upload logs: %s", stderr.String())
		}
		fields := strings.Fields(stdout.String())
		if len(fields) == 0 {
			t.Fatal("load did not print a meeting ID")
		}
		id, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
		if err != nil || id <= 0 {
			t.Fatalf("load output has no valid meeting ID: %q", stdout.String())
		}
		var user, filename, status string
		var data []byte
		err = conn.QueryRow(ctx, `
			SELECT m.user_id, m.file_name, m.file_data, j.status
			FROM meetings m JOIN processing_jobs j ON j.meeting_id = m.id
			WHERE m.id = $1`, id).Scan(&user, &filename, &data, &status)
		if err != nil {
			t.Fatal(err)
		}
		if user != "alice" || filename != "meeting.txt" || !bytes.Equal(data, sample) || status != "created" {
			t.Fatalf("unexpected saved meeting: user=%q file=%q data=%q status=%q", user, filename, data, status)
		}
	}

	if _, err := conn.Exec(ctx, "ALTER TABLE processing_jobs ADD CHECK (meeting_id < 0) NOT VALID"); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--user-id", "bob", "load", path}, &stdout, &stderr); code == 0 || stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatalf("failed load returned code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	var users, meetings, jobs int
	err := conn.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM users),
		       (SELECT count(*) FROM meetings),
		       (SELECT count(*) FROM processing_jobs)`).Scan(&users, &meetings, &jobs)
	if err != nil {
		t.Fatal(err)
	}
	if users != 1 || meetings != 2 || jobs != 2 {
		t.Fatalf("after rollback: users=%d meetings=%d jobs=%d, want 1/2/2", users, meetings, jobs)
	}
}

func TestLoadOutputFailureAfterCommit(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	t.Setenv("DATABASE_URL", dsn)
	path := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(path, []byte("demo"), 0600); err != nil {
		t.Fatal(err)
	}
	readOnly, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()

	var stderr bytes.Buffer
	if code := Run(ctx, []string{"--user-id", "alice", "load", path}, readOnly, &stderr); code != 1 {
		t.Fatalf("exit=%d, want 1", code)
	}
	var id int64
	var jobs int
	err = conn.QueryRow(ctx, `SELECT (SELECT id FROM meetings WHERE user_id='alice'), count(*)
		FROM processing_jobs j JOIN meetings m ON m.id=j.meeting_id
		WHERE m.user_id='alice' AND j.status='created'`).Scan(&id, &jobs)
	if err != nil || jobs != 1 {
		t.Fatalf("queued jobs=%d, err=%v", jobs, err)
	}
	want := fmt.Sprintf("meeting %d already created and queued; could not write ID to stdout\n", id)
	if !strings.HasSuffix(stderr.String(), want) {
		t.Fatalf("stderr=%q, want final diagnostic %q", stderr.String(), want)
	}
}

func TestWorkerCommandProcessesLoad(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	t.Setenv("DATABASE_URL", dsn)
	workerCtx, stop := context.WithCancel(ctx)
	var logs bytes.Buffer
	done := make(chan struct{})
	var code int
	go func() {
		defer close(done)
		code = Run(workerCtx, []string{"worker", "--workers", "1"}, io.Discard, &logs)
	}()
	defer func() {
		stop()
		<-done
		if code != 0 {
			t.Errorf("worker exit=%d: %s", code, logs.String())
		}
	}()
	path := filepath.Join(t.TempDir(), "sample.txt")
	if err := os.WriteFile(path, []byte("demo"), 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--user-id", "alice", "load", path}, &stdout, &stderr); code != 0 {
		t.Fatalf("load: %s", stderr.String())
	}
	var meetingID int64
	if _, err := fmt.Sscanf(stdout.String(), "Meeting ID is %d", &meetingID); err != nil {
		t.Fatal(err)
	}
	for {
		var complete bool
		err := conn.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM processing_jobs j JOIN meetings m ON m.id=j.meeting_id
			WHERE j.status='completed' AND m.transcript=$1 AND m.summary=$2)`, demo.Transcript, demo.Summary).Scan(&complete)
		if err != nil {
			t.Fatal(err)
		}
		if complete {
			stdout.Reset()
			code := run([]string{"--user-id", "alice", "status", strconv.FormatInt(meetingID, 10)}, &stdout, &stderr)
			if code != 0 || !strings.Contains(stdout.String(), "Status: completed\n") {
				t.Fatalf("status: exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
			}
			id := strconv.FormatInt(meetingID, 10)
			for _, check := range []struct {
				args []string
				code int
				want string
			}{
				{[]string{"--user-id", "alice", "list"}, 0, demo.Summary},
				{[]string{"--user-id", "alice", "get", id}, 0, demo.Transcript},
				{[]string{"--user-id", "alice", "find", "ГОТОВИТ ОТЧЁТ"}, 0, demo.Summary},
				{[]string{"--user-id", "bob", "find", "готовит отчёт"}, 0, "No matching meetings"},
				{[]string{"--user-id", "alice", "find", "%_!"}, 0, "No matching meetings"},
				{[]string{"--user-id", "alice", "chat", "--meeting", id, "Кто готовит отчёт?"}, 0, "Отчёт готовит Анна."},
				{[]string{"--user-id", "alice", "chat", "--meeting", id, "-private-question"}, 0, "нет подготовленного ответа"},
				{[]string{"--user-id", "bob", "chat", "--meeting", id, "Кто готовит отчёт?"}, 1, "meeting not found"},
			} {
				stdout.Reset()
				stderr.Reset()
				code := run(check.args, &stdout, &stderr)
				output := stdout.String()
				if check.code != 0 {
					output = stderr.String()
				}
				if strings.Contains(stderr.String(), "private-question") || code != check.code || !strings.Contains(output, check.want) ||
					(check.code != 0 && stdout.Len() != 0) || (check.code == 0 && strings.Contains(stderr.String(), "level=ERROR")) {
					t.Fatalf("%v: exit=%d stdout=%q stderr=%q; want exit=%d and %q",
						check.args, code, stdout.String(), stderr.String(), check.code, check.want)
				}
			}
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-done:
			t.Fatalf("worker stopped early: %s", logs.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestInvalidWorkerCount(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"worker", "--workers", "0"}, io.Discard, &stderr); code == 0 || !strings.Contains(stderr.String(), "--workers") {
		t.Fatalf("exit=%d stderr=%s", code, stderr.String())
	}
}

func TestFindAndChatArguments(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	for _, tt := range []struct {
		args  []string
		usage string
	}{
		{[]string{"find", " "}, "usage: find"},
		{[]string{"chat", "--meeting", "-private-question"}, "usage: chat"},
		{[]string{"chat", "--meeting", "-private-question", "question"}, "usage: chat"},
		{[]string{"chat", "--meeting", "0", "вопрос"}, "usage: chat"},
		{[]string{"chat", "--meeting", "1", " "}, "usage: chat"},
	} {
		var out, diag bytes.Buffer
		code := run(append([]string{"--user-id", "alice"}, tt.args...), &out, &diag)
		if code == 0 || out.Len() != 0 || strings.Contains(diag.String(), "private-question") || !strings.Contains(diag.String(), tt.usage) {
			t.Errorf("%v: exit=%d stdout=%q stderr=%q", tt.args, code, out.String(), diag.String())
		}
	}
}
