package jobs_test

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/jobs"
)

func TestCommandQueueDedupExecutionAndShutdown(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	store, err := db.Open(ctx, filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	q, err := jobs.NewQueue(ctx, store, nil)
	if err != nil {
		t.Fatalf("NewQueue: %v", err)
	}

	tasks, err := q.ListScheduledTasks(ctx)
	if err != nil || len(tasks) < 7 {
		t.Fatalf("ListScheduledTasks = %d, %v; want >=7 seeded tasks", len(tasks), err)
	}

	var ran atomic.Int32
	done := make(chan struct{}, 1)
	q.Register(command.NameCheckHealth, func(_ context.Context, _ *ent.Command) (string, error) {
		ran.Add(1)
		select {
		case done <- struct{}{}:
		default:
		}
		return "All systems healthy", nil
	})

	// Dedup prevents duplicate active entries before Start runs.
	cmd1, created1, err := q.RunTaskNow(ctx, string(command.NameCheckHealth))
	if err != nil || !created1 {
		t.Fatalf("RunTaskNow #1 = %v, %t, %v", cmd1, created1, err)
	}
	cmd2, created2, err := q.RunTaskNow(ctx, string(command.NameCheckHealth))
	if err != nil || created2 || cmd2.ID != cmd1.ID {
		t.Fatalf("RunTaskNow #2 should dedup: created=%t id=%s want=%s err=%v", created2, cmd2.ID, cmd1.ID, err)
	}

	q.Start(ctx)
	awaitAndVerifyCommand(t, q, done, &ran)
}

func awaitAndVerifyCommand(t *testing.T, q *jobs.Queue, done <-chan struct{}, ran *atomic.Int32) {
	t.Helper()
	ctx := t.Context()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for queued CheckHealth command")
	}

	if err := q.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if ran.Load() != 1 {
		t.Fatalf("handler ran %d times, want 1", ran.Load())
	}

	recent, err := q.ListRecentCommands(ctx, 10)
	if err != nil || len(recent) == 0 || recent[0].Status != command.StatusCompleted || recent[0].Message != "All systems healthy" {
		t.Fatalf("unexpected recent commands: %+v, err=%v", recent, err)
	}
}
