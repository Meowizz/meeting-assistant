package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

func run(args []string, stdout, stderr io.Writer) int {
	return runWithContext(context.Background(), args, stdout, stderr)
}

func runWithContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flagSet := flag.NewFlagSet("meeting-assistant", flag.ContinueOnError)
	userID := flagSet.String("user-id", "", "идентификатор пользователя")

	flagSet.SetOutput(stderr)

	if err := flagSet.Parse(args); err != nil {
		fmt.Fprintln(stderr, "error parse CLI arguments")
		return 1
	}

	rest := flagSet.Args()
	if len(rest) > 0 && rest[0] == "worker" {
		if err := workerCommand(ctx, rest[1:], stderr); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}

	if strings.TrimSpace(*userID) == "" {
		fmt.Fprintln(stderr, "zero values userID")
		return 1
	}

	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if len(rest) > 0 && rest[0] == "status" {
		if len(rest) != 2 {
			fmt.Fprintln(stderr, "usage: status <meeting-id>")
			return 1
		}
		id, err := strconv.ParseInt(rest[1], 10, 64)
		if err != nil || id <= 0 {
			fmt.Fprintln(stderr, "meeting ID must be a positive integer")
			return 1
		}
		if err := showStatus(ctx, *userID, id, stdout); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}

	if len(rest) != 2 {
		fmt.Fprintln(stderr, "not enought params")
		return 1
	}

	if rest[0] != "load" {
		fmt.Fprintln(stderr, "error in parametrs")
		return 1
	}

	fileData, err := os.ReadFile(rest[1])
	if err != nil {
		fmt.Fprintln(stderr, "error read file")
		return 1
	}

	pgxCon, err := openDatabase(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer pgxCon.Close(context.Background())

	meetingID, err := createMeeting(ctx, pgxCon, *userID, filepath.Base(rest[1]), fileData)
	if err != nil {
		fmt.Fprintf(stderr, "save meeting: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "Meeting ID is", meetingID)
	return 0
}

func openDatabase(ctx context.Context) (*pgx.Conn, error) {
	dsn := os.Getenv("DATABASE_URL")
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, errors.New("could not connect to PostgreSQL")
	}
	return conn, nil
}

func showStatus(ctx context.Context, userID string, id int64, out io.Writer) error {
	conn, err := openDatabase(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if err := ensureUser(ctx, conn, userID); err != nil {
		return err
	}
	status, err := getMeetingStatus(ctx, conn, userID, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("meeting not found")
	}
	if err != nil {
		return fmt.Errorf("read meeting status: %w", err)
	}
	if _, err := fmt.Fprintf(out, "Meeting ID: %d\nStatus: %s\nCreated: %s\nUpdated: %s\n",
		status.MeetingID, status.Status, status.CreatedAt.UTC().Format(time.RFC3339Nano),
		status.UpdatedAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	if status.ErrorMessage != nil {
		_, err = fmt.Fprintln(out, "Error:", *status.ErrorMessage)
	}
	return err
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	result := runWithContext(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(result)
}
