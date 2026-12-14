package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/Meowizz/meeting-assistant/internal/repository"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func openDatabase(ctx context.Context, dsn string, logger *slog.Logger) (*pgx.Conn, error) {
	if dsn == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, reportDatabaseError(logger, "connect to PostgreSQL", err)
	}
	return conn, nil
}

func openUserDatabase(ctx context.Context, dsn, userID string, logger *slog.Logger) (*pgx.Conn, error) {
	conn, err := openDatabase(ctx, dsn, logger)
	if err != nil {
		return nil, err
	}
	created, err := repository.EnsureUser(ctx, conn, userID)
	if err != nil {
		conn.Close(context.Background())
		return nil, reportDatabaseError(logger, "register user", err)
	}
	if created {
		logger.Info("user registered")
	}
	return conn, nil
}

func reportDatabaseError(logger *slog.Logger, operation string, err error) error {
	reason := failureKind(err)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		logger.Error("database operation failed", "operation", operation, "reason", reason, "sqlstate", pgErr.Code)
	} else {
		logger.Error("database operation failed", "operation", operation, "reason", reason)
	}
	return fmt.Errorf("%s: %s", operation, reason)
}

func failureKind(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), pgconn.Timeout(err):
		return "timeout"
	default:
		return "request failed"
	}
}
