// Copyright The Pit Project Owners. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// Please see https://officer.openpit.dev and the OWNERS file for details.

package relational

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go.openpit.dev/officer/framework/scheduler"
	"time"
)

func schedulerColumns(job scheduler.Job) ([]any, error) {
	if err := job.Validate(); err != nil {
		return nil, err
	}
	var next, run, started, attempt, lastID, lastAttempt any
	if !job.Next.At.IsZero() {
		next = TimeString(job.Next.At)
	}
	if job.Active != nil {
		run = job.Active.ID
		started, attempt = TimeString(job.Active.StartedAt), job.Active.Attempt
	}
	if job.Last != nil {
		lastID, lastAttempt = job.Last.ID, job.Last.Attempt
	}
	spec, err := json.Marshal(job.Spec)
	if err != nil {
		return nil, err
	}
	return []any{string(spec), job.State, next, job.Next.Day, job.Next.Skip,
		job.CompletedRuns, run, started, attempt, lastID, lastAttempt,
		job.Error, job.Revision, job.ID}, nil
}

const schedulerJobSelect = `SELECT j.job_id, j.spec, j.state, j.next_at,
 j.next_day, j.next_skip, j.completed_runs, j.run_id, j.run_started_at,
 j.run_attempt, j.error, j.revision, j.last_run_id, e.record
 FROM scheduler_job j LEFT JOIN scheduler_execution e
 ON j.last_run_id = e.run_id AND j.last_attempt = e.attempt`

func ScanSchedulerJob(row sqlScanner) (scheduler.Job, error) {
	var job scheduler.Job
	var spec string
	var next, run, started, lastID, last sql.NullString
	var attempt sql.NullInt64
	if err := row.Scan(&job.ID, &spec, &job.State, &next, &job.Next.Day,
		&job.Next.Skip, &job.CompletedRuns, &run, &started, &attempt,
		&job.Error, &job.Revision, &lastID, &last); err != nil {
		return scheduler.Job{}, err
	}
	if err := json.Unmarshal([]byte(spec), &job.Spec); err != nil {
		return scheduler.Job{}, err
	}
	if next.Valid {
		parsed, err := ParseStoredTime("scheduler next_at", next.String)
		if err != nil {
			return scheduler.Job{}, err
		}
		job.Next.At = parsed
	}
	if run.Valid {
		parsed, err := ParseStoredTime("scheduler run_started_at", started.String)
		if err != nil {
			return scheduler.Job{}, err
		}
		if !attempt.Valid {
			return scheduler.Job{}, fmt.Errorf("stored scheduler claim has no attempt")
		}
		job.Active = &scheduler.Run{ID: run.String, JobID: job.ID,
			Attempt: attempt.Int64, Occurrence: job.Next, StartedAt: parsed}
	}
	if lastID.Valid != last.Valid {
		return scheduler.Job{}, fmt.Errorf("stored scheduler last execution is missing")
	}
	if last.Valid {
		var execution scheduler.Execution
		if err := json.Unmarshal([]byte(last.String), &execution); err != nil {
			return scheduler.Job{}, err
		}
		job.Last = &execution
	}
	if err := job.Validate(); err != nil {
		return scheduler.Job{}, fmt.Errorf("store: invalid scheduled job: %w", err)
	}
	return job, nil
}

func InsertSchedulerJob(ctx context.Context, q sqlExecer, job scheduler.Job) error {
	args, err := schedulerColumns(job)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx,
		`INSERT INTO scheduler_job (spec, state, next_at, next_day, next_skip,
		 completed_runs, run_id, run_started_at, run_attempt, last_run_id,
		 last_attempt, error, revision, job_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, args...)
	if err != nil {
		return fmt.Errorf("store: create scheduled job: %w", err)
	}
	return nil
}

func UpdateSchedulerJob(ctx context.Context, q sqlExecer, job scheduler.Job, guard, runID string) error {
	previous := job.Revision
	job.Revision++
	args, err := schedulerColumns(job)
	if err != nil {
		return err
	}
	args = append(args, previous)
	if runID != "" {
		args = append(args, runID)
	}
	result, err := q.ExecContext(ctx,
		`UPDATE scheduler_job SET spec = ?, state = ?, next_at = ?, next_day = ?, next_skip = ?,
		 completed_runs = ?, run_id = ?, run_started_at = ?, run_attempt = ?,
		 last_run_id = ?, last_attempt = ?, error = ?, revision = ?
		 WHERE job_id = ? AND revision = ? AND `+guard, args...)
	if err != nil {
		return fmt.Errorf("store: update scheduled job: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return scheduler.ErrConflict
	}
	return nil
}

func InsertSchedulerExecution(ctx context.Context, q sqlExecer, execution scheduler.Execution) error {
	if err := execution.Validate(); err != nil {
		return err
	}
	record, err := json.Marshal(execution)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx,
		`INSERT INTO scheduler_execution (run_id, attempt, job_id, record) VALUES (?, ?, ?, ?)`,
		execution.ID, execution.Attempt, execution.JobID, string(record))
	return err
}

func InterruptedSchedulerJob(job *scheduler.Job, now time.Time, reason string) scheduler.Execution {
	execution := scheduler.Execution{
		Run: *job.Active, FinishedAt: now.UTC(), Outcome: scheduler.Interrupted, Error: reason,
	}
	job.State, job.Active, job.Last = scheduler.Interrupted, nil, &execution
	job.Error = reason
	return execution
}

func ListSchedulerExecutions(ctx context.Context, q sqlQueryer, jobID string) (result []scheduler.Execution, resultErr error) {
	rows, err := q.QueryContext(ctx,
		`SELECT record FROM scheduler_execution WHERE (? = '' OR job_id = ?) ORDER BY run_id, attempt`, jobID, jobID)
	if err != nil {
		return nil, err
	}
	defer func() { resultErr = errors.Join(resultErr, rows.Close()) }()
	out := make([]scheduler.Execution, 0)
	for rows.Next() {
		var raw string
		var execution scheduler.Execution
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &execution); err != nil {
			return nil, err
		}
		if err := execution.Validate(); err != nil {
			return nil, err
		}
		out = append(out, execution)
	}
	return out, rows.Err()
}
