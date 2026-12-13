package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/Meowizz/meeting-assistant/internal/testdb"
)

func TestListRejectsArguments(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	var out, diag bytes.Buffer
	code := run([]string{"--user-id", "alice", "list", "1"}, &out, &diag)
	if code == 0 || out.Len() != 0 || diag.String() != "usage: list\n" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, out.String(), diag.String())
	}
}

func TestListPostgres(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	t.Setenv("DATABASE_URL", dsn)
	create := func(user, fileName string) int64 {
		t.Helper()
		idCreated, err := repository.CreateMeeting(ctx, conn, user, fileName, []byte("demo"))
		id := idCreated.MeetingID
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	oldID := create("alice", "finished.txt")
	failedID := create("alice", "failed.txt")
	newID := create("alice", "pending.txt")
	create("bob", "private.txt")

	results := repository.NewJobResults(conn)
	job, ok, err := repository.ClaimNextJob(ctx, conn)
	if err != nil || !ok || job.MeetingID != oldID {
		t.Fatalf("claim: job=%+v ok=%v err=%v", job, ok, err)
	}
	if err := results.SaveTranscript(ctx, job.ID, oldID, "Транскрипция"); err != nil {
		t.Fatal(err)
	}
	if err := results.SaveSummary(ctx, job.ID, oldID, "Краткая выжимка"); err != nil {
		t.Fatal(err)
	}
	if err := results.CompleteJob(ctx, job.ID); err != nil {
		t.Fatal(err)
	}
	job, ok, err = repository.ClaimNextJob(ctx, conn)
	if err != nil || !ok || job.MeetingID != failedID {
		t.Fatalf("claim: job=%+v ok=%v err=%v", job, ok, err)
	}
	if err := results.SaveTranscript(ctx, job.ID, failedID, "Сохранённая транскрипция"); err != nil {
		t.Fatal(err)
	}
	if err := results.FailJob(ctx, job.ID, "summarization failed"); err != nil {
		t.Fatal(err)
	}

	list := func(user string) string {
		t.Helper()
		var out, diag bytes.Buffer
		if code := run([]string{"--user-id", user, "list"}, &out, &diag); code != 0 || strings.Contains(diag.String(), "level=ERROR") {
			t.Fatalf("list %s: exit=%d stderr=%q", user, code, diag.String())
		}
		return out.String()
	}
	lines := strings.Split(strings.TrimSuffix(list("alice"), "\n"), "\n")
	if len(lines) != 6 || lines[1] != "File: pending.txt" || lines[3] != "File: failed.txt" ||
		lines[5] != "Summary: Краткая выжимка" {
		t.Fatalf("unexpected Alice output: %q", lines)
	}
	checkLine := func(line string, id int64, status string) {
		t.Helper()
		date, ok := strings.CutPrefix(line, fmt.Sprintf("Meeting ID: %d | Created: ", id))
		date, found := strings.CutSuffix(date, " | Status: "+status)
		createdAt, err := time.Parse(time.RFC3339Nano, date)
		if !ok || !found || err != nil || createdAt.Location() != time.UTC {
			t.Fatalf("unexpected line for meeting %d: %q", id, line)
		}
	}
	checkLine(lines[0], newID, "created")
	checkLine(lines[2], failedID, "failed")
	checkLine(lines[4], oldID, "completed")
	if out := list("charlie"); out != "No meetings\n" {
		t.Fatalf("empty list: stdout=%q", out)
	}
}

func TestListAndFindPages(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	t.Setenv("DATABASE_URL", dsn)
	const n = 2 * repository.MeetingPageSize
	_, err := conn.Exec(ctx, `INSERT INTO users VALUES ('alice'),('bob')`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(ctx, `WITH m AS (
 INSERT INTO meetings(user_id,file_name,file_data,transcript) SELECT CASE WHEN i % 2 = 1 THEN 'alice' ELSE 'bob' END,'file','demo','needle'
 FROM generate_series(1,$1::int) i RETURNING id)
 INSERT INTO processing_jobs(meeting_id) SELECT id FROM m`, 2*n)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"list"}, {"find", "needle"}} {
		var out, diag bytes.Buffer
		if code := Run(ctx, append([]string{"--user-id", "alice"}, args...), &out, &diag); code != 0 {
			t.Fatal(diag.String())
		}
		var ids []int
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(line, "Meeting ID: ") {
				var id int
				if _, err := fmt.Sscanf(line, "Meeting ID: %d", &id); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, id)
			}
		}
		if len(ids) != n {
			t.Fatalf("%v: got %d results, want %d", args, len(ids), n)
		}
		for i, id := range ids {
			if id != 2*(n-i)-1 {
				t.Fatalf("%v: unexpected ID %d at index %d", args, id, i)
			}
		}
		if strings.Contains(out.String(), "No ") {
			t.Fatalf("unexpected empty page message for %v", args)
		}
	}
}

func TestMeetingOutputCancellation(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	testURL, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf("meeting_output_%d", time.Now().UnixNano())
	params := testURL.Query()
	params.Set("application_name", tag)
	testURL.RawQuery = params.Encode()
	t.Setenv("DATABASE_URL", testURL.String())
	var meetingID string
	if _, err := conn.Exec(ctx, `INSERT INTO users VALUES ('alice')`); err != nil {
		t.Fatal(err)
	}
	err = conn.QueryRow(ctx, `
 WITH m AS (INSERT INTO meetings(user_id,file_name,file_data,transcript,summary)
 VALUES ('alice','demo','demo',repeat('needle ', 600000),repeat('x', 4000000)) RETURNING id)
 INSERT INTO processing_jobs(meeting_id,status,error_message)
 SELECT id,'failed',repeat('x', 4000000) FROM m RETURNING meeting_id::text`).Scan(&meetingID)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"list"}, {"find", "needle"}, {"get", meetingID}, {"status", meetingID}} {
		t.Run(args[0], func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer w.Close()
			child, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			var code int
			var diag bytes.Buffer
			go func() {
				defer close(done)
				code = Run(child, append([]string{"--user-id", "alice"}, args...), w, &diag)
			}()
			defer func() { cancel(); r.Close(); <-done }()
			readTimeout := time.AfterFunc(4*time.Second, func() { _ = r.Close() })
			defer readTimeout.Stop()
			var first [1]byte
			if _, err := r.Read(first[:]); err != nil {
				t.Fatal(err)
			}
			// PostgreSQL may still list a connection while processing its termination.
			deadline := time.Now().Add(time.Second)
			for {
				var sessions int
				if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE application_name=$1`, tag).Scan(&sessions); err != nil {
					t.Fatal(err)
				}
				if sessions == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("during output: sessions=%d, want 0", sessions)
				}
				time.Sleep(10 * time.Millisecond)
			}
			cancel()
			select {
			case <-done:
				if code != 1 || !strings.Contains(diag.String(), "canceled") {
					t.Fatalf("exit %d: %s", code, diag.String())
				}
			case <-time.After(2 * time.Second):
				t.Fatal("output remained blocked after cancellation")
			}
		})
	}
}
