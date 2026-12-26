package web

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/acquisition"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	interactiveSearchTimeout  = 90 * time.Second
	interactiveSearchFastWait = 120 * time.Millisecond
	interactiveSearchRunTTL   = 5 * time.Minute
	interactiveSearchMaxRuns  = 32
)

type interactiveSearchRun struct {
	id        string
	seriesID  uuid.UUID
	req       acquisition.SearchRequest
	createdAt time.Time
	done      chan struct{}

	mu       sync.RWMutex
	running  bool
	snapshot acquisition.SearchProgressSnapshot
	errMsg   string
}

type interactiveSearchTracker struct {
	mu      sync.Mutex
	runs    map[string]*interactiveSearchRun
	cancels map[string]context.CancelFunc
	closed  bool
}

func newInteractiveSearchTracker() *interactiveSearchTracker {
	return &interactiveSearchTracker{
		runs:    make(map[string]*interactiveSearchRun),
		cancels: make(map[string]context.CancelFunc),
	}
}

func (t *interactiveSearchTracker) stopAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	for id, cancel := range t.cancels {
		cancel()
		delete(t.cancels, id)
	}
}

func (t *interactiveSearchTracker) start(
	reqCtx context.Context,
	acq AcquisitionService,
	cache *interactiveSearchCache,
	seriesID uuid.UUID,
	req acquisition.SearchRequest,
) *interactiveSearchRun {
	run := &interactiveSearchRun{
		id:        uuid.NewString(),
		seriesID:  seriesID,
		req:       req,
		createdAt: time.Now(),
		done:      make(chan struct{}),
		running:   true,
	}

	runCtx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), interactiveSearchTimeout)

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		cancel()
		run.running = false
		run.errMsg = "server shutting down"
		close(run.done)
		return run
	}
	t.pruneLocked()
	t.runs[run.id] = run
	t.cancels[run.id] = cancel
	t.mu.Unlock()

	go func() {
		defer func() {
			cancel()
			t.mu.Lock()
			delete(t.cancels, run.id)
			t.mu.Unlock()
			close(run.done)
		}()

		resp, err := acq.InteractiveSearchWithProgress(runCtx, req, func(snap acquisition.SearchProgressSnapshot) {
			run.mu.Lock()
			run.snapshot = snap
			run.mu.Unlock()
		})

		run.mu.Lock()
		if err != nil {
			run.errMsg = err.Error()
		} else if resp != nil {
			run.snapshot.SeriesTitle = resp.SeriesTitle
			run.snapshot.TargetLabel = resp.TargetLabel
			run.snapshot.EnabledIndexers = resp.EnabledIndexers
			run.snapshot.CompletedCount = resp.EnabledIndexers
			run.snapshot.Running = false
			run.snapshot.Candidates = resp.Candidates
			run.snapshot.Warnings = resp.Warnings
		}
		finalView := run.buildViewLocked()
		finalView.Running = false
		finalView.PollURL = ""
		run.mu.Unlock()

		// Populate cache BEFORE publishing run.running = false so no sort/filter click
		// rendered from the final poll response can ever race ahead of cache insertion.
		if cache != nil && err == nil {
			cache.putWithID(run.id, finalView)
		}

		run.mu.Lock()
		run.running = false
		run.mu.Unlock()
	}()

	select {
	case <-run.done:
	case <-time.After(interactiveSearchFastWait):
	case <-reqCtx.Done():
	}

	return run
}

func (t *interactiveSearchTracker) get(seriesID, runID string) (*interactiveSearchRun, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked()
	run, ok := t.runs[runID]
	if !ok || run.seriesID.String() != seriesID {
		return nil, false
	}
	return run, true
}

func (t *interactiveSearchTracker) pruneLocked() {
	cutoff := time.Now().Add(-interactiveSearchRunTTL)
	for id, run := range t.runs {
		run.mu.RLock()
		isRunning := run.running
		run.mu.RUnlock()
		if !isRunning && run.createdAt.Before(cutoff) {
			delete(t.runs, id)
		}
	}
	for len(t.runs) >= interactiveSearchMaxRuns {
		var oldestID string
		var oldestAt time.Time
		for id, run := range t.runs {
			if oldestID == "" || run.createdAt.Before(oldestAt) {
				oldestID = id
				oldestAt = run.createdAt
			}
		}
		if oldestID == "" {
			break
		}
		delete(t.runs, oldestID)
	}
}

func (r *interactiveSearchRun) view() view.InteractiveSearchView {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.buildViewLocked()
}

func (r *interactiveSearchRun) buildViewLocked() view.InteractiveSearchView {
	resp := &acquisition.SearchResponse{
		SeriesTitle:       r.snapshot.SeriesTitle,
		TargetLabel:       r.snapshot.TargetLabel,
		EnabledIndexers:   r.snapshot.EnabledIndexers,
		IndexerPriorities: r.snapshot.IndexerPriorities,
		Candidates:        r.snapshot.Candidates,
		Warnings:          append([]string(nil), r.snapshot.Warnings...),
	}
	if r.errMsg != "" {
		resp.Warnings = append(resp.Warnings, r.errMsg)
	}

	v := buildInteractiveSearchView(r.seriesID, r.req, resp)
	v.SearchID = r.id
	v.Running = r.running
	v.CompletedCount = r.snapshot.CompletedCount
	if r.running {
		chID, volID := "", ""
		if r.req.ChapterID != nil {
			chID = r.req.ChapterID.String()
		}
		if r.req.VolumeID != nil {
			volID = r.req.VolumeID.String()
		}
		v.PollURL = view.QueryURL("/series/"+r.seriesID.String()+"/search/poll/"+r.id, [][2]string{
			{"chapter_id", chID},
			{"volume_id", volID},
		})
	}
	v.Indexers = make([]view.IndexerProgressView, 0, len(r.snapshot.Indexers))
	for _, idx := range r.snapshot.Indexers {
		v.Indexers = append(v.Indexers, view.IndexerProgressView{
			IndexerName:  idx.IndexerName,
			State:        idx.State,
			Phase:        idx.Phase,
			HitCount:     idx.HitCount,
			ElapsedLabel: formatElapsedMS(idx.ElapsedMS),
			Error:        idx.Error,
		})
	}
	return v
}

func formatElapsedMS(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}
