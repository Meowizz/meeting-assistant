// Package cli разбирает команды, настраивает зависимости и выводит результаты.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Meowizz/meeting-assistant/internal/config"
)

// Run выполняет одну команду по аргументам без имени программы и возвращает код выхода.
// Результат записывается в stdout, диагностика и журнал — в stderr.
// Переданные потоки принадлежат вызывающей стороне.
// Для операций пользовательских команд Run задаёт дедлайн 20 секунд.
// Воркер работает до отмены ctx.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return runCommand(ctx, args, func(context.Context) io.Writer { return stdout }, stderr)
}

// RunProcess выполняет команду с потоками процесса. Точка входа должна завершить
// процесс после возврата, чтобы операционная система освободила заблокированный stdout.
func RunProcess(ctx context.Context, args []string) int {
	return runCommand(ctx, args, processStdout, os.Stderr)
}

func runCommand(ctx context.Context, args []string, stdoutFor func(context.Context) io.Writer, stderr io.Writer) int {
	flagSet := flag.NewFlagSet("meeting-assistant", flag.ContinueOnError)
	userID := flagSet.String("user-id", "", "идентификатор пользователя")

	flagSet.SetOutput(stderr)

	if err := flagSet.Parse(args); err != nil {
		fmt.Fprintln(stderr, "error parse CLI arguments")
		return 1
	}

	logger := slog.New(slog.NewTextHandler(stderr, nil))
	cfg := config.FromEnv(os.Getenv)
	rest := flagSet.Args()
	commands := []string{"load", "list", "status", "get", "find", "chat", "worker"}
	if len(rest) == 0 {
		fmt.Fprintln(stderr, "missing command. Available commands:", strings.Join(commands, ", "))
		return 1
	}
	command := rest[0]
	if !slices.Contains(commands, command) {
		fmt.Fprintln(stderr, "unknown command. Available commands:", strings.Join(commands, ", "))
		return 1
	}
	if command == "worker" {
		if err := workerCommand(ctx, cfg, rest[1:], stderr); err != nil {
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
	stdout := stdoutFor(ctx)
	var err error
	switch command {
	case "chat":
		err = chatCommand(ctx, cfg, *userID, rest[1:], stdout, logger)
	case "list":
		if len(rest) != 1 {
			err = errors.New("usage: list")
			break
		}
		err = printMeetingPages(ctx, cfg.DatabaseURL, *userID, "", stdout, logger)
	case "find":
		if len(rest) != 2 || strings.TrimSpace(rest[1]) == "" {
			err = errors.New("usage: find <phrase>")
			break
		}
		err = printMeetingPages(ctx, cfg.DatabaseURL, *userID, strings.TrimSpace(rest[1]), stdout, logger)
	case "get", "status":
		err = readMeeting(ctx, cfg.DatabaseURL, *userID, command, rest[1:], stdout, logger)
	case "load":
		if len(rest) != 2 || rest[1] == "" {
			err = errors.New("usage: load <path>")
			break
		}
		err = loadMeeting(ctx, cfg.DatabaseURL, *userID, rest[1], stdout, logger)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
