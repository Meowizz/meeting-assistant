package main

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestLoadPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to a PostgreSQL URL to run the integration test")
	}
	testURL, err := url.Parse(dsn)
	if err != nil || (testURL.Scheme != "postgres" && testURL.Scheme != "postgresql") {
		t.Fatal("TEST_DATABASE_URL must be a PostgreSQL URL")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	defer conn.Close(context.Background())

	schema := fmt.Sprintf("meeting_test_%d", time.Now().UnixNano())
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(cleanup, "DROP SCHEMA "+quotedSchema+" CASCADE"); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	}()
	if _, err := conn.Exec(ctx, "SET search_path TO "+quotedSchema+", public"); err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("migrations/000001_init.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, string(migration)); err != nil {
		t.Fatal(err)
	}

	params := testURL.Query()
	params.Set("search_path", schema+",public")
	testURL.RawQuery = params.Encode()
	t.Setenv("DATABASE_URL", testURL.String())
	sample := []byte("Тестовая встреча\n")
	path := filepath.Join(t.TempDir(), "meeting.txt")
	if err := os.WriteFile(path, sample, 0600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	for range 2 {
		stdout.Reset()
		stderr.Reset()
		if code := run([]string{"--user-id", "alice", "load", path}, &stdout, &stderr); code != 0 {
			t.Fatalf("load failed with code %d: %s", code, stderr.String())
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

	// Reject new jobs so the third insert fails after the user and meeting inserts.
	if _, err := conn.Exec(ctx, "ALTER TABLE processing_jobs ADD CHECK (meeting_id < 0) NOT VALID"); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--user-id", "bob", "load", path}, &stdout, &stderr); code == 0 || stdout.Len() != 0 || stderr.Len() == 0 {
		t.Fatalf("failed load returned code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	var users, meetings, jobs int
	err = conn.QueryRow(ctx, `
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
