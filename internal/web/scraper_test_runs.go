package web

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/indexer/scanlator"
	"github.com/ddervisis/ChapterCity/web/templates/view"
)

const (
	scraperTestTimeout      = 60 * time.Second
	scraperTestFastWait     = 120 * time.Millisecond
	scraperTestRunTTL       = 5 * time.Minute
	scraperTestMaxStoredRun = 32
)

type scraperTestRun struct {
	id        string
	defID     string
	createdAt time.Time
	done      chan struct{}

	mu         sync.RWMutex
	running    bool
	statusText string
	report     scanlator.TestReport
	errMsg     string
}

type scraperTestTracker struct {
	mu      sync.Mutex
	runs    map[string]*scraperTestRun
	cancels map[string]context.CancelFunc
	closed  bool
}

func newScraperTestTracker() *scraperTestTracker {
	return &scraperTestTracker{
		runs:    make(map[string]*scraperTestRun),
		cancels: make(map[string]context.CancelFunc),
	}
}

func (t *scraperTestTracker) stopAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	for id, cancel := range t.cancels {
		cancel()
		delete(t.cancels, id)
	}
}

func (t *scraperTestTracker) start(reqCtx context.Context, acq AcquisitionService, defID, query string) *scraperTestRun {
	run := &scraperTestRun{
		id:         uuid.NewString(),
		defID:      defID,
		createdAt:  time.Now(),
		done:       make(chan struct{}),
		running:    true,
		statusText: "Step 1/3 · Searching series catalog…",
		report: scanlator.TestReport{
			DefinitionID: defID,
			Query:        query,
		},
	}

	runCtx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), scraperTestTimeout)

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

		report, err := acq.TestDefinitionWithProgress(runCtx, defID, query, func(step string, partial scanlator.TestReport) {
			run.mu.Lock()
			run.statusText = step
			run.report = partial
			run.mu.Unlock()
		})

		run.mu.Lock()
		run.running = false
		run.statusText = ""
		if err != nil {
			run.errMsg = err.Error()
		} else {
			run.report = report
		}
		run.mu.Unlock()
	}()

	// Fast-path: if the test completes almost immediately (e.g. local or fast source), return the final result directly.
	timer := time.NewTimer(scraperTestFastWait)
	defer timer.Stop()
	select {
	case <-run.done:
	case <-timer.C:
	}

	return run
}

func (t *scraperTestTracker) get(defID, runID string) (*scraperTestRun, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	run, ok := t.runs[runID]
	if !ok || run.defID != defID {
		return nil, false
	}
	return run, true
}

func (t *scraperTestTracker) pruneLocked() {
	cutoff := time.Now().Add(-scraperTestRunTTL)
	for id, r := range t.runs {
		if r.createdAt.Before(cutoff) {
			delete(t.runs, id)
		}
	}
	if len(t.runs) < scraperTestMaxStoredRun {
		return
	}
	// Evict oldest finished runs when map reaches cap.
	for id, r := range t.runs {
		r.mu.RLock()
		done := !r.running
		r.mu.RUnlock()
		if done {
			delete(t.runs, id)
			if len(t.runs) < scraperTestMaxStoredRun {
				return
			}
		}
	}
}

func (r *scraperTestRun) snapshot() view.ScraperTestView {
	r.mu.RLock()
	defer r.mu.RUnlock()

	v := scraperTestReportToView(r.report)
	v.RunID = r.id
	v.Running = r.running
	v.StatusText = r.statusText
	if r.errMsg != "" {
		v.Error = r.errMsg
	}
	if v.DefinitionID == "" {
		v.DefinitionID = r.defID
	}
	return v
}

func scraperTestReportToView(report scanlator.TestReport) view.ScraperTestView {
	v := view.ScraperTestView{
		DefinitionID:   report.DefinitionID,
		DefinitionName: report.DefinitionName,
		Query:          report.Query,
		SamplePages:    report.SamplePages,
		Error:          report.Error,
	}
	for _, h := range report.SeriesHits {
		v.SeriesHits = append(v.SeriesHits, h.Title)
	}
	for _, ch := range report.SampleChapters {
		label := "Ch. " + ch.NumberDisplay
		if ch.Title != "" {
			label += " — " + ch.Title
		}
		v.SampleChapters = append(v.SampleChapters, label)
	}
	return v
}
