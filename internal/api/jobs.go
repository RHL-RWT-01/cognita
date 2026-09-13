// Asynchronous parse job HTTP handlers and the worker runner. A client
// submits a document to POST /v1/jobs, receives a job id, and polls
// GET /v1/jobs/{id} until it succeeds, then fetches GET /v1/jobs/{id}/result.
// The runner performs the parse off the request path and stores the result in
// the per-user document library, so a finished job is also reachable via the
// /v1/documents routes.
package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/cognita/cognita/internal/document"
	"github.com/cognita/cognita/internal/jobs"
	"github.com/cognita/cognita/internal/ocr"
)

// handleCreateJob enqueues an asynchronous parse and returns 202 with the job.
func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	if s.jobs == nil {
		writeError(w, &apiError{status: http.StatusNotFound, message: "asynchronous parsing is not enabled on this server"})
		return
	}
	data, filename, _, err := s.readDocument(r)
	if err != nil {
		writeError(w, err)
		return
	}
	langs, err := requestLanguages(r)
	if err != nil {
		writeError(w, err)
		return
	}
	popts, err := parseOptions(r, langs)
	if err != nil {
		writeError(w, err)
		return
	}

	// Enforce the per-user daily limit at submission time so a job is only
	// queued when the user has quota. The parse itself consumes the quota when
	// the worker runs (via recordParse), matching the synchronous path.
	if !s.enforceDailyLimit(w, r) {
		return
	}

	job := &jobs.Job{
		OwnerID:      s.docOwner(r),
		Filename:     filename,
		Mode:         popts.Mode,
		Languages:    popts.LanguageHint,
		Instructions: popts.Instructions,
		Data:         data,
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.jobs.Enqueue(ctx, job); err != nil {
		s.log.Error("enqueue job", "error", err)
		writeError(w, &apiError{status: http.StatusServiceUnavailable, message: "could not enqueue job"})
		return
	}
	if s.metrics != nil {
		s.metrics.jobs.Inc("enqueued")
	}
	// Charge the quota at submission (the request still carries the key/session
	// here; the worker runs later without them). The parse audit is still
	// written by the worker.
	s.recordUsage(r)
	w.Header().Set("Location", "/v1/jobs/"+job.ID)
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	job, ok := s.lookupJob(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	if s.jobs == nil {
		writeError(w, &apiError{status: http.StatusNotFound, message: "asynchronous parsing is not enabled on this server"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	list, err := s.jobs.List(ctx, s.docOwner(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

// handleJobResult returns the parsed document for a succeeded job in the same
// shape as POST /v1/parse (honouring ?include and ?image_data). It returns 409
// while the job is still pending/running and 422 for a failed job.
func (s *Server) handleJobResult(w http.ResponseWriter, r *http.Request) {
	job, ok := s.lookupJob(w, r)
	if !ok {
		return
	}
	switch job.Status {
	case jobs.StatusFailed:
		writeError(w, &apiError{status: http.StatusUnprocessableEntity, message: job.Error})
		return
	case jobs.StatusSucceeded:
		// fall through
	default:
		writeError(w, &apiError{status: http.StatusConflict, message: "job is not finished yet"})
		return
	}

	doc, err := s.store.Get(s.docOwner(r), job.DocumentID)
	if err != nil {
		writeError(w, &apiError{status: http.StatusNotFound, message: "job result is no longer available"})
		return
	}
	include := includeSet(r.URL.Query().Get("include"))
	resp, err := s.buildParseResponse(doc, include, r.URL.Query().Get("image_data") == "omit")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// lookupJob resolves the {id} path job for the request owner, writing the
// error response on failure.
func (s *Server) lookupJob(w http.ResponseWriter, r *http.Request) (*jobs.Job, bool) {
	if s.jobs == nil {
		writeError(w, &apiError{status: http.StatusNotFound, message: "asynchronous parsing is not enabled on this server"})
		return nil, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	job, err := s.jobs.Get(ctx, s.docOwner(r), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, jobs.ErrNotFound) {
			writeError(w, &apiError{status: http.StatusNotFound, message: "job not found"})
		} else {
			writeError(w, err)
		}
		return nil, false
	}
	return job, true
}

// runJob is the jobs.Runner: it parses the job's document (reusing the parse
// cache), stores the result in the owner's document library, and records the
// parse event. It returns the stored document id.
func (s *Server) runJob(ctx context.Context, job *jobs.Job) (string, error) {
	start := time.Now()
	popts := document.ProcessOptions{
		Mode:         job.Mode,
		LanguageHint: job.Languages,
		Instructions: job.Instructions,
	}

	doc, cacheHit := s.manager.Cached(job.Data, popts)
	if cacheHit {
		if s.metrics != nil {
			s.metrics.parseCache.Inc("hit")
		}
	} else {
		if s.metrics != nil {
			s.metrics.parseCache.Inc("miss")
		}
		var err error
		doc, err = s.manager.ProcessWith(ocr.WithLanguages(ctx, job.Languages), job.Data, popts)
		if err != nil {
			return "", err
		}
		if s.metrics != nil {
			mode, _ := doc.Metadata.Custom["parse_mode"].(string)
			if mode == "" {
				mode = document.ModeCode
			}
			s.metrics.parseSeconds.Observe(time.Since(start).Seconds(), string(doc.SourceFormat), mode)
		}
		s.recordParseFor("", job.OwnerID, doc, job.Filename, job.Languages, len(job.Data), start)
	}

	if _, err := s.store.Put(job.OwnerID, doc, job.Filename); err != nil {
		return "", err
	}
	return doc.ID, nil
}

// jobHook feeds terminal job outcomes into the metrics counter. It is passed to
// the worker pool by the caller.
func (s *Server) jobHook(st jobs.Status) {
	if s.metrics != nil {
		s.metrics.jobs.Inc(string(st))
	}
}

// RunJob exposes the runner for wiring a worker pool.
func (s *Server) RunJob(ctx context.Context, job *jobs.Job) (string, error) {
	return s.runJob(ctx, job)
}

// JobHook exposes the metrics hook for wiring a worker pool.
func (s *Server) JobHook(st jobs.Status) { s.jobHook(st) }
