package jobs

import (
	"context"
	"sync"
	"time"
)

// MemoryStore is an in-process job store. Jobs are lost on restart and are not
// shared across instances; it is the default when durable storage is not
// configured (single-instance deployments, development, tests).
type MemoryStore struct {
	mu    sync.Mutex
	jobs  map[string]*Job
	order []string // enqueue order, for FIFO claiming
}

// NewMemoryStore returns an empty in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{jobs: map[string]*Job{}}
}

func (s *MemoryStore) Enqueue(_ context.Context, j *Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.ID = newID()
	j.Status = StatusPending
	j.CreatedAt = time.Now().UTC()
	j.SizeBytes = len(j.Data)
	stored := *j
	s.jobs[j.ID] = &stored
	s.order = append(s.order, j.ID)
	return nil
}

func (s *MemoryStore) Claim(_ context.Context) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.order {
		j := s.jobs[id]
		if j != nil && j.Status == StatusPending {
			now := time.Now().UTC()
			j.Status = StatusRunning
			j.StartedAt = &now
			out := *j // includes Data for the worker
			return &out, nil
		}
	}
	return nil, ErrNoJobs
}

func (s *MemoryStore) Complete(_ context.Context, id, documentID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return ErrNotFound
	}
	now := time.Now().UTC()
	j.Status = StatusSucceeded
	j.DocumentID = documentID
	j.FinishedAt = &now
	j.Data = nil // release the input once done
	return nil
}

func (s *MemoryStore) Fail(_ context.Context, id, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return ErrNotFound
	}
	now := time.Now().UTC()
	j.Status = StatusFailed
	j.Error = message
	j.FinishedAt = &now
	j.Data = nil
	return nil
}

func (s *MemoryStore) Get(_ context.Context, ownerID, id string) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil || j.OwnerID != ownerID {
		return nil, ErrNotFound
	}
	return copyWithoutData(j), nil
}

func (s *MemoryStore) List(_ context.Context, ownerID string) ([]*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []*Job{}
	// order holds oldest-first; walk backwards for newest-first.
	for i := len(s.order) - 1; i >= 0; i-- {
		j := s.jobs[s.order[i]]
		if j != nil && j.OwnerID == ownerID {
			out = append(out, copyWithoutData(j))
		}
	}
	return out, nil
}

func copyWithoutData(j *Job) *Job {
	out := *j
	out.Data = nil
	return &out
}
