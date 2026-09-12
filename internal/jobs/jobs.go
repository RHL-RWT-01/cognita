// Package jobs implements the asynchronous parse job model: a client submits
// a document, receives a job id immediately, and polls for the result. It
// exists so slow parses (large PDFs, VLM transcription) are not bound by HTTP
// request timeouts.
//
// The package is deliberately storage- and pipeline-agnostic. A Store persists
// jobs (in-memory or MongoDB); a Pool of workers claims pending jobs and hands
// each to a Runner supplied by the caller, which performs the actual parse and
// stores the result. This keeps jobs free of any dependency on the document
// manager or the HTTP layer.
package jobs

import (
	"context"
	"errors"
	"time"
)

// Status is a job's lifecycle state.
type Status string

// Job lifecycle: pending -> running -> (succeeded | failed).
const (
	StatusPending   Status = "pending"
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
)

// ErrNoJobs is returned by Claim when the queue holds no pending job.
var ErrNoJobs = errors.New("jobs: no pending job")

// ErrNotFound is returned when no job matches the requested owner and id.
var ErrNotFound = errors.New("jobs: not found")

// Job is one queued parse request and its outcome. Data holds the raw upload
// and is only consumed while the job runs; stores may clear it once the job
// reaches a terminal state.
type Job struct {
	ID           string     `json:"id"`
	OwnerID      string     `json:"-"`
	Status       Status     `json:"status"`
	Filename     string     `json:"filename,omitempty"`
	Mode         string     `json:"mode,omitempty"`
	Languages    string     `json:"languages,omitempty"`
	Instructions string     `json:"-"`
	Data         []byte     `json:"-"`
	SizeBytes    int        `json:"size_bytes"`
	DocumentID   string     `json:"document_id,omitempty"`
	Error        string     `json:"error,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

// Terminal reports whether the job has reached a final state.
func (j *Job) Terminal() bool {
	return j.Status == StatusSucceeded || j.Status == StatusFailed
}

// Store persists jobs. Enqueue and Claim operate across all owners (the pool
// drains a single shared queue); Get and List are scoped to an owner so the
// API never leaks one user's jobs to another. Implementations must be safe for
// concurrent use.
type Store interface {
	// Enqueue records a new pending job. The job's ID, Status and CreatedAt
	// are set by the store.
	Enqueue(ctx context.Context, j *Job) error
	// Claim atomically transitions the oldest pending job to running and
	// returns it (with its input Data), or ErrNoJobs when none is pending.
	Claim(ctx context.Context) (*Job, error)
	// Complete marks a running job succeeded and records its result document.
	Complete(ctx context.Context, id, documentID string) error
	// Fail marks a running job failed with the given message.
	Fail(ctx context.Context, id, message string) error
	// Get returns the owner's job (without input Data), or ErrNotFound.
	Get(ctx context.Context, ownerID, id string) (*Job, error)
	// List returns the owner's jobs, newest first (without input Data).
	List(ctx context.Context, ownerID string) ([]*Job, error)
}
