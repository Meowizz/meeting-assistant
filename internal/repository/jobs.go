package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ClaimedJob содержит идентификаторы задачи и встречи, а также содержимое файла.
type ClaimedJob struct {
	ID        int64
	MeetingID int64
	FileData  []byte
}

type transactionBeginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

// ClaimNextJob переводит первую свободную задачу из created в processing,
// пропуская заблокированные строки. При пустой очереди возвращает false и nil.
// Перед подтверждением захвата проверяет отмену ctx. После этой проверки
// завершает транзакцию с отдельным таймаутом и возвращает задачу после коммита.
func ClaimNextJob(ctx context.Context, db transactionBeginner) (ClaimedJob, bool, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return ClaimedJob{}, false, fmt.Errorf("begin job claim: %w", err)
	}
	defer rollbackTx(ctx, tx)

	const query = `
		WITH candidate AS (
			SELECT id
			FROM processing_jobs
			WHERE status = 'created'
			ORDER BY id
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		),
		claimed AS (
			UPDATE processing_jobs AS j
			SET status = 'processing', updated_at = clock_timestamp()
			FROM candidate AS c
			WHERE j.id = c.id
			RETURNING j.id, j.meeting_id
		)
		SELECT c.id, c.meeting_id, m.file_data
		FROM claimed AS c
		JOIN meetings AS m ON m.id = c.meeting_id`
	var job ClaimedJob
	err = tx.QueryRow(ctx, query).Scan(&job.ID, &job.MeetingID, &job.FileData)
	if errors.Is(err, pgx.ErrNoRows) {
		return ClaimedJob{}, false, nil
	}
	if err != nil {
		return ClaimedJob{}, false, fmt.Errorf("claim next job: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return ClaimedJob{}, false, err
	}

	// Once the claim is accepted, shutdown must not interrupt its commit confirmation.
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := tx.Commit(commitCtx); err != nil {
		return ClaimedJob{}, false, fmt.Errorf("commit job claim: %w", err)
	}
	return job, true, nil
}

type jobExecutor interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
}

// JobResults сохраняет результаты обработки и проверяет допустимость переходов статуса.
type JobResults struct {
	db jobExecutor
}

func (r JobResults) exec(ctx context.Context, statement string, args ...any) (pgconn.CommandTag, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return r.db.Exec(ctx, statement, args...)
}

// SaveTranscript сохраняет транскрипцию и переводит задачу из processing в transcribed
// одним SQL-оператором.
func (r JobResults) SaveTranscript(ctx context.Context, jobID, meetingID int64, transcript string) error {
	const query = `
		WITH transitioned AS (
			UPDATE processing_jobs
			SET status = 'transcribed', updated_at = now()
			WHERE id = $1 AND meeting_id = $2 AND status = 'processing'
			RETURNING meeting_id
		)
		UPDATE meetings AS m
		SET transcript = $3
		FROM transitioned AS t
		WHERE m.id = t.meeting_id`
	result, err := r.exec(ctx, query, jobID, meetingID, transcript)
	if err != nil {
		return fmt.Errorf("save transcript: %w", err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("save transcript: job %d for meeting %d is not processing", jobID, meetingID)
	}
	return nil
}

// SaveSummary сохраняет выжимку и переводит задачу из transcribed в summarized
// одним SQL-оператором.
func (r JobResults) SaveSummary(ctx context.Context, jobID, meetingID int64, summary string) error {
	const query = `
		WITH transitioned AS (
			UPDATE processing_jobs
			SET status = 'summarized', updated_at = now()
			WHERE id = $1 AND meeting_id = $2 AND status = 'transcribed'
			RETURNING meeting_id
		)
		UPDATE meetings AS m
		SET summary = $3
		FROM transitioned AS t
		WHERE m.id = t.meeting_id`
	result, err := r.exec(ctx, query, jobID, meetingID, summary)
	if err != nil {
		return fmt.Errorf("save summary: %w", err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("save summary: job %d for meeting %d is not transcribed", jobID, meetingID)
	}
	return nil
}

// CompleteJob переводит задачу из summarized в completed.
func (r JobResults) CompleteJob(ctx context.Context, jobID int64) error {
	const query = `
		UPDATE processing_jobs
		SET status = 'completed', updated_at = now()
		WHERE id = $1 AND status = 'summarized'`
	result, err := r.exec(ctx, query, jobID)
	if err != nil {
		return fmt.Errorf("complete job: %w", err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("complete job: job %d is not summarized", jobID)
	}
	return nil
}

// ErrJobNotActive означает, что при попытке записать ошибку активная задача не найдена.
var ErrJobNotActive = errors.New("job is not in an active status")

// FailJob записывает ошибку и переводит активную задачу в failed.
// Для задачи, которую нельзя перевести в failed, возвращает обёрнутый ErrJobNotActive.
func (r JobResults) FailJob(ctx context.Context, jobID int64, message string) error {
	const query = `
		UPDATE processing_jobs
		SET status = 'failed', error_message = $2, updated_at = now()
		WHERE id = $1 AND status IN ('processing', 'transcribed', 'summarized')`
	result, err := r.exec(ctx, query, jobID, message)
	if err != nil {
		return fmt.Errorf("fail job: %w", err)
	}
	if result.RowsAffected() != 1 {
		return fmt.Errorf("fail job %d: %w", jobID, ErrJobNotActive)
	}
	return nil
}

// NewJobResults создаёт хранилище результатов на переданном соединении или пуле.
func NewJobResults(db jobExecutor) JobResults { return JobResults{db: db} }
