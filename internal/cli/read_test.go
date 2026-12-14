package cli

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/Meowizz/meeting-assistant/internal/testdb"
)

func TestStatusArguments(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	for _, tt := range []struct {
		args    []string
		message string
	}{
		{[]string{"status"}, "usage: status <meeting-id>"},
		{[]string{"status", "1", "extra"}, "usage: status <meeting-id>"},
		{[]string{"status", "0"}, "meeting ID must be a positive integer"},
		{[]string{"status", "-1"}, "meeting ID must be a positive integer"},
		{[]string{"status", "abc"}, "meeting ID must be a positive integer"},
		{[]string{"status", "9223372036854775808"}, "meeting ID must be a positive integer"},
	} {
		var out, diag bytes.Buffer
		code := run(append([]string{"--user-id", "alice"}, tt.args...), &out, &diag)
		if code == 0 || out.Len() != 0 || diag.String() != tt.message+"\n" {
			t.Errorf("%v: exit=%d stdout=%q stderr=%q", tt.args, code, out.String(), diag.String())
		}
	}
}

func TestStatusPostgres(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	t.Setenv("DATABASE_URL", dsn)
	idCreated, err := repository.CreateMeeting(ctx, conn, "alice", "demo.txt", []byte("demo"))
	id := idCreated.MeetingID
	if err != nil {
		t.Fatal(err)
	}
	check := func(status, reason string) {
		t.Helper()
		var created, updated time.Time
		if err := conn.QueryRow(ctx, `SELECT created_at, updated_at FROM meetings m JOIN processing_jobs j ON j.meeting_id=m.id WHERE m.id=$1`, id).Scan(&created, &updated); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("Meeting ID: %d\nStatus: %s\nCreated: %s\nUpdated: %s\n", id, status, created.UTC().Format(time.RFC3339Nano), updated.UTC().Format(time.RFC3339Nano))
		if reason != "" {
			want += "Error: " + reason + "\n"
		}
		var out, diag bytes.Buffer
		code := run([]string{"--user-id", "alice", "status", strconv.FormatInt(id, 10)}, &out, &diag)
		if code != 0 || out.String() != want || diag.Len() != 0 {
			t.Fatalf("exit=%d stdout=%q stderr=%q; want %q", code, out.String(), diag.String(), want)
		}
	}
	check("created", "")
	job, ok, err := repository.ClaimNextJob(ctx, conn)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	check("processing", "")
	store := repository.NewJobResults(conn)
	if err := store.FailJob(ctx, job.ID, "speech recognition failed"); err != nil {
		t.Fatal(err)
	}
	check("failed", "speech recognition failed")
	for _, requested := range []int64{id, id + 1} {
		var out, diag bytes.Buffer
		code := run([]string{"--user-id", "bob", "status", strconv.FormatInt(requested, 10)}, &out, &diag)
		if code == 0 || out.Len() != 0 || !strings.HasSuffix(diag.String(), "meeting not found\n") {
			t.Fatalf("unauthorized or missing: exit=%d stdout=%q stderr=%q", code, out.String(), diag.String())
		}
	}
}

func TestGetArguments(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	for _, tt := range []struct {
		args       []string
		diagnostic string
	}{
		{[]string{"get"}, "usage: get <meeting-id>\n"},
		{[]string{"get", "1", "extra"}, "usage: get <meeting-id>\n"},
		{[]string{"get", "0"}, "meeting ID must be a positive integer\n"},
		{[]string{"get", "abc"}, "meeting ID must be a positive integer\n"},
	} {
		var out, diag bytes.Buffer
		code := run(append([]string{"--user-id", "alice"}, tt.args...), &out, &diag)
		if code == 0 || out.Len() != 0 || diag.String() != tt.diagnostic {
			t.Errorf("%v: exit=%d stdout=%q stderr=%q", tt.args, code, out.String(), diag.String())
		}
	}
}

func TestGetPostgres(t *testing.T) {
	ctx, conn, dsn := testdb.Setup(t)
	t.Setenv("DATABASE_URL", dsn)
	idCreated, err := repository.CreateMeeting(ctx, conn, "alice", "demo.txt", []byte("demo"))
	id := idCreated.MeetingID
	if err != nil {
		t.Fatal(err)
	}
	check := func(user string, id int64, wantCode int, wantOutput, wantDiagnostic string) {
		t.Helper()
		var out, diag bytes.Buffer
		code := run([]string{"--user-id", user, "get", strconv.FormatInt(id, 10)}, &out, &diag)
		gotDiagnostic := diag.String()
		if user == "bob" {
			_, gotDiagnostic, _ = strings.Cut(gotDiagnostic, "\n")
		}
		if code != wantCode || out.String() != wantOutput || gotDiagnostic != wantDiagnostic {
			t.Fatalf("get %d as %s: exit=%d stdout=%q stderr=%q; want %d %q %q",
				id, user, code, out.String(), diag.String(), wantCode, wantOutput, wantDiagnostic)
		}
	}

	check("alice", id, 1, "", "transcript is not available\n")
	job, ok, err := repository.ClaimNextJob(ctx, conn)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	results := repository.NewJobResults(conn)
	text := "Первая строка\nВторая строка\n"
	if err := results.SaveTranscript(ctx, job.ID, id, text); err != nil {
		t.Fatal(err)
	}
	check("alice", id, 0, text, "")
	check("bob", id, 1, "", "meeting not found\n")
	check("alice", id+1, 1, "", "meeting not found\n")

	if err := results.FailJob(ctx, job.ID, "summarization failed"); err != nil {
		t.Fatal(err)
	}
	check("alice", id, 0, text, "")
}
