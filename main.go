package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func run(args []string, stdout, stderr io.Writer) int {
	flagSet := flag.NewFlagSet("meeting-assistant", flag.ContinueOnError)
	userID := flagSet.String("user-id", "", "идентификатор пользователя")

	flagSet.SetOutput(stderr)

	if err := flagSet.Parse(args); err != nil {
		fmt.Fprintln(stderr, "error parse CLI arguments")
		return 1
	}

	rest := flagSet.Args()

	if strings.TrimSpace(*userID) == "" {
		fmt.Fprintln(stderr, "zero values userID")
		return 1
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

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	dsn := os.Getenv("DATABASE_URL")

	if strings.TrimSpace(dsn) == "" {
		fmt.Fprintln(stderr, "dsn in empty")
		return 1
	}

	pgxCon, err := pgx.Connect(ctx, dsn)

	if err != nil {
		fmt.Fprintln(stderr, "error connection to database")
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

func main() {
	result := run(os.Args[1:], os.Stdout, os.Stderr)
	os.Exit(result)
}
