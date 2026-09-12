package jobs

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// errRecovered marks a job that failed because its runner panicked.
var errRecovered = errors.New("job failed: internal error")

// Runner performs the work for one claimed job and returns the id of the
// stored result document. An error marks the job failed. It is supplied by the
// caller (the API layer), keeping this package independent of the document
// pipeline.
type Runner func(ctx context.Context, j *Job) (documentID string, err error)

// Hook observes job completions for metrics/logging. It is optional.
type Hook func(status Status)

// Pool runs a fixed number of workers that drain the store's queue.
type Pool struct {
	store   Store
	run     Runner
	hook    Hook
	log     *slog.Logger
	workers int
	poll    time.Duration
	timeout time.Duration

	quit chan struct{}
	wg   sync.WaitGroup
}

// Options configures a Pool.
type Options struct {
	// Workers is the number of concurrent workers (default 2).
	Workers int
	// Poll is how long a worker waits before re-checking an empty queue
	// (default 1s).
	Poll time.Duration
	// Timeout bounds a single job's run (default 10m). A job exceeding it is
	// failed.
	Timeout time.Duration
	// Hook, if set, is called with each job's terminal status.
	Hook Hook
	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// NewPool builds a worker pool. It does not start until Start is called.
func NewPool(store Store, run Runner, opts Options) *Pool {
	if opts.Workers <= 0 {
		opts.Workers = 2
	}
	if opts.Poll <= 0 {
		opts.Poll = time.Second
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Minute
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Pool{
		store:   store,
		run:     run,
		hook:    opts.Hook,
		log:     opts.Logger,
		workers: opts.Workers,
		poll:    opts.Poll,
		timeout: opts.Timeout,
		quit:    make(chan struct{}),
	}
}

// Start launches the workers.
func (p *Pool) Start() {
	for i := 0; i < p.workers; i++ {
		p.wg.Add(1)
		go p.worker()
	}
	p.log.Info("job workers started", "workers", p.workers)
}

// Stop signals the workers to finish the job in hand and exit, then waits.
func (p *Pool) Stop() {
	close(p.quit)
	p.wg.Wait()
}

func (p *Pool) worker() {
	defer p.wg.Done()
	for {
		select {
		case <-p.quit:
			return
		default:
		}

		job, err := p.store.Claim(context.Background())
		if err == ErrNoJobs {
			// Idle: wait a beat, but wake early on shutdown.
			select {
			case <-p.quit:
				return
			case <-time.After(p.poll):
			}
			continue
		}
		if err != nil {
			p.log.Error("job claim failed", "error", err)
			select {
			case <-p.quit:
				return
			case <-time.After(p.poll):
			}
			continue
		}
		p.process(job)
	}
}

func (p *Pool) process(job *Job) {
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()

	// Guard against a panic in the runner taking a worker down with it.
	docID, err := func() (id string, rerr error) {
		defer func() {
			if rec := recover(); rec != nil {
				p.log.Error("job runner panicked", "job", job.ID, "panic", rec)
				rerr = errRecovered
			}
		}()
		return p.run(ctx, job)
	}()

	if err != nil {
		if ferr := p.store.Fail(context.Background(), job.ID, err.Error()); ferr != nil {
			p.log.Error("marking job failed", "job", job.ID, "error", ferr)
		}
		p.log.Info("job failed", "job", job.ID, "owner", job.OwnerID, "error", err)
		p.fire(StatusFailed)
		return
	}
	if cerr := p.store.Complete(context.Background(), job.ID, docID); cerr != nil {
		p.log.Error("marking job complete", "job", job.ID, "error", cerr)
	}
	p.log.Info("job succeeded", "job", job.ID, "owner", job.OwnerID, "document", docID)
	p.fire(StatusSucceeded)
}

func (p *Pool) fire(st Status) {
	if p.hook != nil {
		p.hook(st)
	}
}
