package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	"github.com/rs/zerolog/log"
)

const (
	executionStatusRunning   = "running"
	executionStatusCompleted = "completed"
	executionStatusAborted   = "aborted"
	executionStatusFailed    = "failed"

	executionStatusCheck = "backtest_execution_status_check"

	// ExecutionSweepTimeout bounds the restart sweep that finishes leftover
	// running executions. ListRunning and ResultCommitted otherwise wait
	// with no deadline.
	ExecutionSweepTimeout = 2 * time.Minute

	// executionStatusTimeout bounds one status write.
	executionStatusTimeout = 10 * time.Second
)

var executionStatusByName = map[string]backtest.ExecutionStatus{
	executionStatusRunning:   backtest.ExecutionStatus_EXECUTION_STATUS_RUNNING,
	executionStatusCompleted: backtest.ExecutionStatus_EXECUTION_STATUS_COMPLETED,
	executionStatusAborted:   backtest.ExecutionStatus_EXECUTION_STATUS_ABORTED,
	executionStatusFailed:    backtest.ExecutionStatus_EXECUTION_STATUS_FAILED,
}

func executionStatusName(status backtest.ExecutionStatus) (string, error) {
	for name, stored := range executionStatusByName {
		if stored == status {
			return name, nil
		}
	}
	return "", fmt.Errorf("execution status %s is unknown", status)
}

func applyExecutionStatus(execution *backtest.Execution, status, reason sql.NullString) error {
	if execution == nil {
		return errors.New("execution is missing")
	}
	if !status.Valid || strings.TrimSpace(status.String) == "" {
		return fmt.Errorf("execution %s status is missing", execution.GetId())
	}
	parsed, ok := executionStatusByName[status.String]
	if !ok {
		return fmt.Errorf("execution %s status %q is unknown", execution.GetId(), status.String)
	}
	text := ""
	if reason.Valid {
		text = reason.String
	}
	switch parsed {
	case backtest.ExecutionStatus_EXECUTION_STATUS_UNSPECIFIED:
		return fmt.Errorf("execution %s status %q is unknown", execution.GetId(), status.String)
	case backtest.ExecutionStatus_EXECUTION_STATUS_RUNNING, backtest.ExecutionStatus_EXECUTION_STATUS_COMPLETED:
		if strings.TrimSpace(text) != "" {
			return fmt.Errorf("execution %s status %s has a reason", execution.GetId(), status.String)
		}
	case backtest.ExecutionStatus_EXECUTION_STATUS_ABORTED, backtest.ExecutionStatus_EXECUTION_STATUS_FAILED:
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("execution %s status %s has no reason", execution.GetId(), status.String)
		}
	}
	execution.Status = parsed
	execution.StatusReason = text
	return nil
}

// MigrateExecutionStatus adds status and status_reason, then backfills.
// A row with a stored period is COMPLETED. Any other row is ABORTED with
// the sentence for a run saved before statuses existed. Calling it twice
// is safe. A row that still has no status after the backfill stays, and
// the migration fails.
func MigrateExecutionStatus(ctx context.Context, conn postgres.Query) error {
	if _, err := conn.Exec(ctx, `ALTER TABLE backtest_execution ADD COLUMN IF NOT EXISTS status text`); err != nil {
		return fmt.Errorf("backtest_execution: status column: %w", err)
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE backtest_execution ADD COLUMN IF NOT EXISTS status_reason text`); err != nil {
		return fmt.Errorf("backtest_execution: status reason column: %w", err)
	}
	if _, err := conn.Exec(ctx, `
		UPDATE backtest_execution e
		SET status = $1, status_reason = NULL
		WHERE e.status IS NULL
		  AND EXISTS (
			SELECT 1 FROM backtest_execution_period p
			WHERE p.backtest_execution = e.id
		  )`, executionStatusCompleted); err != nil {
		return fmt.Errorf("backtest_execution: backfill completed: %w", err)
	}
	if _, err := conn.Exec(ctx, `
		UPDATE backtest_execution
		SET status = $1, status_reason = $2
		WHERE status IS NULL`, executionStatusAborted, usercopy.ExecutionStatusBackfill()); err != nil {
		return fmt.Errorf("backtest_execution: backfill aborted: %w", err)
	}
	var bad bool
	if err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM backtest_execution
			WHERE status IS NULL
			   OR status NOT IN ('running', 'completed', 'aborted', 'failed')
			   OR (status IN ('running', 'completed') AND status_reason IS NOT NULL)
			   OR (status IN ('aborted', 'failed') AND (status_reason IS NULL OR char_length(status_reason) = 0))
		)`).Scan(&bad); err != nil {
		return fmt.Errorf("backtest_execution: scan status: %w", err)
	}
	if bad {
		return fmt.Errorf("backtest_execution: rows violate status")
	}
	if _, err := conn.Exec(ctx, `ALTER TABLE backtest_execution ALTER COLUMN status SET NOT NULL`); err != nil {
		return fmt.Errorf("backtest_execution: status not null: %w", err)
	}
	exists, err := tableConstraintExists(ctx, conn, "backtest_execution", executionStatusCheck)
	if err != nil {
		return err
	}
	if exists {
		return nil
	}
	if _, err := conn.Exec(ctx, `
		ALTER TABLE backtest_execution
			ADD CONSTRAINT backtest_execution_status_check
			CHECK (
				(status IN ('running', 'completed') AND status_reason IS NULL)
				OR (status IN ('aborted', 'failed') AND status_reason IS NOT NULL AND char_length(status_reason) > 0)
			)`); err != nil {
		return fmt.Errorf("backtest_execution: status check: %w", err)
	}
	return nil
}

// RunningExecution is an execution a restart found still running.
type RunningExecution struct {
	ID      string
	Session string
}

// ListRunning returns executions whose status is running.
func (db *Execution) ListRunning(ctx context.Context) ([]RunningExecution, error) {
	rows, err := db.Conn.Query(ctx, `
		SELECT id, COALESCE(session, '')
		FROM backtest_execution
		WHERE status = $1
		ORDER BY id`, executionStatusRunning)
	if err != nil {
		return nil, fmt.Errorf("failed to list running executions: %w", err)
	}
	defer rows.Close()
	var listed []RunningExecution
	for rows.Next() {
		var row RunningExecution
		if err := rows.Scan(&row.ID, &row.Session); err != nil {
			return nil, fmt.Errorf("failed to read a running execution: %w", err)
		}
		listed = append(listed, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list running executions: %w", err)
	}
	return listed, nil
}

// ResultCommitted reports whether StoreResult's transaction is present.
// That transaction writes the return basis and the foreign-dividend count,
// then every period, and commits them together.
func (db *Execution) ResultCommitted(ctx context.Context, executionID string) (bool, error) {
	if strings.TrimSpace(executionID) == "" {
		return false, errors.New("execution id is empty")
	}
	var committed bool
	err := db.Conn.QueryRow(ctx, `
		SELECT
			e.return_basis IN ('total', 'adjusted_close')
			AND e.foreign_dividends_gross IS NOT NULL
			AND EXISTS (
				SELECT 1 FROM backtest_execution_period p
				WHERE p.backtest_execution = e.id
			)
		FROM backtest_execution e
		WHERE e.id = $1`, executionID).Scan(&committed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, fmt.Errorf("execution %s was not found", executionID)
	}
	if err != nil {
		return false, fmt.Errorf("failed to read execution result: %w", err)
	}
	return committed, nil
}

func (db *Execution) finishIfRunning(ctx context.Context, id, status, reason string) (bool, error) {
	if strings.TrimSpace(id) == "" {
		return false, errors.New("execution id is empty")
	}
	name, err := executionStatusName(executionStatusByName[status])
	if err != nil || name != status {
		return false, fmt.Errorf("execution status %q is unknown", status)
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), executionStatusTimeout)
	defer cancel()
	var reasonValue any
	if reason == "" {
		reasonValue = nil
	} else {
		reasonValue = reason
	}
	tag, err := db.Conn.Exec(writeCtx, `
		UPDATE backtest_execution
		SET status = $2, status_reason = $3
		WHERE id = $1 AND status = $4`,
		id, status, reasonValue, executionStatusRunning)
	if err != nil {
		return false, fmt.Errorf("failed to mark execution %s %s: %w", id, status, err)
	}
	return tag.RowsAffected() > 0, nil
}

// CompleteIfRunning marks the execution completed only while it is running.
func (db *Execution) CompleteIfRunning(ctx context.Context, id string) (bool, error) {
	return db.finishIfRunning(ctx, id, executionStatusCompleted, "")
}

// AbortIfRunning marks the execution aborted only while it is running.
// A row that already finished is left as it is.
func (db *Execution) AbortIfRunning(ctx context.Context, id, reason string) (bool, error) {
	if strings.TrimSpace(reason) == "" {
		return false, fmt.Errorf("abort execution %s: reason is empty", id)
	}
	return db.finishIfRunning(ctx, id, executionStatusAborted, reason)
}

// FailIfRunning marks the execution failed only while it is running.
func (db *Execution) FailIfRunning(ctx context.Context, id, reason string) (bool, error) {
	if strings.TrimSpace(reason) == "" {
		return false, fmt.Errorf("fail execution %s: reason is empty", id)
	}
	return db.finishIfRunning(ctx, id, executionStatusFailed, reason)
}

// AbortRunningInSession marks every running execution of the session aborted.
func (db *Execution) AbortRunningInSession(ctx context.Context, sessionID, reason string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session id is empty")
	}
	if strings.TrimSpace(reason) == "" {
		return errors.New("abort reason is empty")
	}
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), executionStatusTimeout)
	defer cancel()
	if _, err := db.Conn.Exec(writeCtx, `
		UPDATE backtest_execution
		SET status = $2, status_reason = $3
		WHERE session = $1 AND status = $4`,
		sessionID, executionStatusAborted, reason, executionStatusRunning); err != nil {
		return fmt.Errorf("failed to abort running executions for session %s: %w", sessionID, err)
	}
	return nil
}

// RecoverInterruptedExecutions finishes every running execution. A stored
// result, the basis and at least one period from StoreResult's transaction,
// marks the execution completed. Anything else marks it aborted: a restart
// is not a strategy error or a foreverbull error. Each write matches only
// a row that is still running.
func RecoverInterruptedExecutions(ctx context.Context, conn postgres.Query) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, ExecutionSweepTimeout)
		defer cancel()
	}
	executions := Execution{Conn: conn}
	running, err := executions.ListRunning(ctx)
	if err != nil {
		return err
	}
	var completed, aborted int
	for _, row := range running {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("recover interrupted executions: %w", err)
		}
		stored, storedErr := executions.ResultCommitted(ctx, row.ID)
		if storedErr != nil {
			return storedErr
		}
		if stored {
			wrote, markErr := executions.CompleteIfRunning(ctx, row.ID)
			if markErr != nil {
				return markErr
			}
			if wrote {
				completed++
			}
			continue
		}
		wrote, markErr := executions.AbortIfRunning(ctx, row.ID, usercopy.ExecutionInterrupted())
		if markErr != nil {
			return markErr
		}
		if wrote {
			aborted++
		}
	}
	log.Info().Int("completed", completed).Int("aborted", aborted).Msg("executions left by a restart were finished")
	return nil
}
