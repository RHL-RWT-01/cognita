package jobs

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryStoreLifecycle(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()

	j := &Job{OwnerID: "u1", Filename: "a.pdf", Data: []byte("bytes")}
	if err := s.Enqueue(ctx, j); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if j.ID == "" || j.Status != StatusPending || j.SizeBytes != 5 {
		t.Fatalf("enqueue did not populate job: %+v", j)
	}

	claimed, err := s.Claim(ctx)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if claimed.Status != StatusRunning || string(claimed.Data) != "bytes" {
		t.Fatalf("claim should return running job with data: %+v", claimed)
	}
	if _, err := s.Claim(ctx); !errors.Is(err, ErrNoJobs) {
		t.Fatalf("second claim should be ErrNoJobs, got %v", err)
	}

	if err := s.Complete(ctx, claimed.ID, "doc123"); err != nil {
		t.Fatalf("complete: %v", err)
	}
	got, err := s.Get(ctx, "u1", claimed.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status != StatusSucceeded || got.DocumentID != "doc123" {
		t.Fatalf("unexpected completed job: %+v", got)
	}
	if got.Data != nil {
		t.Fatal("Get must not return input data")
	}
}

func TestMemoryStoreOwnerScoping(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	a := &Job{OwnerID: "alice"}
	b := &Job{OwnerID: "bob"}
	_ = s.Enqueue(ctx, a)
	_ = s.Enqueue(ctx, b)

	if _, err := s.Get(ctx, "alice", b.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("alice must not read bob's job, got %v", err)
	}
	list, _ := s.List(ctx, "alice")
	if len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("alice should see only her job, got %+v", list)
	}
}

func TestMemoryStoreClaimIsFIFO(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	first := &Job{OwnerID: "u"}
	second := &Job{OwnerID: "u"}
	_ = s.Enqueue(ctx, first)
	_ = s.Enqueue(ctx, second)
	c, _ := s.Claim(ctx)
	if c.ID != first.ID {
		t.Fatal("claim should return the oldest pending job first")
	}
}

func TestPoolProcessesJobs(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	for i := 0; i < 5; i++ {
		_ = s.Enqueue(ctx, &Job{OwnerID: "u", Data: []byte("x")})
	}

	var ran int64
	var done sync.WaitGroup
	done.Add(5)
	pool := NewPool(s, func(_ context.Context, j *Job) (string, error) {
		atomic.AddInt64(&ran, 1)
		done.Done()
		return "doc-" + j.ID, nil
	}, Options{Workers: 3, Poll: 5 * time.Millisecond})
	pool.Start()
	defer pool.Stop()

	waitOrFail(t, &done, 2*time.Second)
	if atomic.LoadInt64(&ran) != 5 {
		t.Fatalf("expected 5 runs, got %d", ran)
	}
}

func TestPoolMarksFailureAndRecoversPanic(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()
	failJob := &Job{OwnerID: "u"}
	panicJob := &Job{OwnerID: "u"}
	_ = s.Enqueue(ctx, failJob)
	_ = s.Enqueue(ctx, panicJob)

	pool := NewPool(s, func(_ context.Context, j *Job) (string, error) {
		if j.ID == panicJob.ID {
			panic("boom")
		}
		return "", errors.New("kaboom")
	}, Options{Workers: 1, Poll: 5 * time.Millisecond})
	pool.Start()
	defer pool.Stop()

	waitFor(t, 2*time.Second, func() bool {
		f, _ := s.Get(ctx, "u", failJob.ID)
		p, _ := s.Get(ctx, "u", panicJob.ID)
		return f.Status == StatusFailed && p.Status == StatusFailed
	})
	f, _ := s.Get(ctx, "u", failJob.ID)
	if f.Error != "kaboom" {
		t.Fatalf("expected failure message recorded, got %q", f.Error)
	}
}

func waitOrFail(t *testing.T, wg *sync.WaitGroup, d time.Duration) {
	t.Helper()
	ch := make(chan struct{})
	go func() { wg.Wait(); close(ch) }()
	select {
	case <-ch:
	case <-time.After(d):
		t.Fatal("timed out waiting for jobs")
	}
}

func waitFor(t *testing.T, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}
