package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/Meowizz/meeting-assistant/internal/config"
	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/jackc/pgx/v5"
)

func chatCommand(ctx context.Context, cfg config.Config, userID string, args []string, out io.Writer, logger *slog.Logger) error {
	flags := flag.NewFlagSet("chat", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.Int64("meeting", 0, "meeting ID")
	if len(args) < 2 {
		return errors.New("usage: chat --meeting <id> <question>")
	}
	question := strings.TrimSpace(args[len(args)-1])
	if err := flags.Parse(args[:len(args)-1]); err != nil || *id <= 0 || flags.NArg() != 0 || question == "" {
		return errors.New("usage: chat --meeting <id> <question>")
	}
	llm, err := configuredLLM(cfg.LLMProvider)
	if err != nil {
		return err
	}
	load := func(ctx context.Context, user string, id int64) (*string, *string, error) {
		return readChatMaterials(ctx, cfg.DatabaseURL, user, id, logger)
	}
	answer, err := answerMeetingQuestion(ctx, *id, userID, question, load, llm, logger)
	if err != nil {
		return err
	}
	return writeOutput(ctx, out, func(out io.Writer) error {
		_, err := fmt.Fprintln(out, answer)
		return err
	})
}

type questionAnswerer interface {
	Answer(context.Context, string, string) (string, error)
}

func answerMeetingQuestion(ctx context.Context, id int64, userID, question string,
	load func(context.Context, string, int64) (*string, *string, error), llm questionAnswerer, logger *slog.Logger) (string, error) {
	transcript, summary, err := load(ctx, userID, id)
	if err != nil {
		return "", err
	}
	if transcript == nil {
		return "", errors.New("transcript is not available")
	}
	materials := "Транскрипция\n" + *transcript
	if summary != nil {
		materials += "\n\nВыжимка\n" + *summary
	}
	logger = logger.With("meeting_id", id)
	logger.Info("calling LLM", "operation", "answer")
	answer, err := llm.Answer(ctx, question, materials)
	if err != nil {
		logger.Warn("LLM request failed", "operation", "answer", "reason", failureKind(err))
		return "", fmt.Errorf("answer question: %s", failureKind(err))
	}
	return answer, nil
}

func readChatMaterials(ctx context.Context, dsn, userID string, meetingID int64, logger *slog.Logger) (*string, *string, error) {
	conn, err := openUserDatabase(ctx, dsn, userID, logger)
	if err != nil {
		return nil, nil, err
	}
	defer conn.Close(context.Background())
	transcript, summary, err := repository.GetMeetingMaterials(ctx, conn, userID, meetingID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, errors.New("meeting not found")
	}
	if err != nil {
		return nil, nil, reportDatabaseError(logger, "read meeting materials", err)
	}
	return transcript, summary, nil
}
