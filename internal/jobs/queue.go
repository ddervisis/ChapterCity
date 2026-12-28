// Package jobs implements Chapter City's Servarr-style durable SQLite Command Queue,
// bounded worker lanes (metadata, indexer, library), deduplication, and periodic Scheduled Tasks.
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/db"
	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/command"
	"github.com/ddervisis/ChapterCity/internal/ent/scheduledtask"
)

// Handler executes a single queued Command and returns a human-readable completion message.
type Handler func(ctx context.Context, cmd *ent.Command) (string, error)

// EnqueueInput describes a new command submitted to the durable SQLite Command Queue.
type EnqueueInput struct {
	Name     command.Name
	DedupKey string
	Body     map[string]any
}

type defaultTaskDef struct {
	name            command.Name
	intervalMinutes int
}

var defaultScheduledTasks = []defaultTaskDef{
	{name: command.NameRssSync, intervalMinutes: 30},
	{name: command.NameRefreshSeries, intervalMinutes: 720},
	{name: command.NameDiskScan, intervalMinutes: 1440},
	{name: command.NameSyncDefinitions, intervalMinutes: 1440},
	{name: command.NameCheckHealth, intervalMinutes: 360},
	{name: command.NameHousekeeping, intervalMinutes: 1440},
	{name: command.NameBackupDatabase, intervalMinutes: 10080},
}

// Queue manages SQLite-backed background commands, bounded per-lane workers, and scheduled tasks.
type Queue struct {
	store  *db.Store
	logger *slog.Logger

	mu       sync.RWMutex
	handlers map[command.Name]Handler

	notifyCh map[command.Lane]chan struct{}
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	started  bool
}

// NewQueue constructs the Command Queue, aborts stale crashed commands, and seeds default Scheduled Tasks.
func NewQueue(ctx context.Context, store *db.Store, logger *slog.Logger) (*Queue, error) {
	if logger == nil {
		logger = slog.Default()
	}

	q := &Queue{
		store:    store,
		logger:   logger,
		handlers: make(map[command.Name]Handler),
		notifyCh: map[command.Lane]chan struct{}{
			command.LaneMetadata: make(chan struct{}, 1),
			command.LaneIndexer:  make(chan struct{}, 1),
			command.LaneLibrary:  make(chan struct{}, 1),
		},
	}

	if err := q.abortInterruptedCommands(ctx); err != nil {
		return nil, err
	}
	if err := q.seedScheduledTasks(ctx); err != nil {
		return nil, err
	}

	return q, nil
}

// Register binds a Handler to a Command name (must be called before Start).
func (q *Queue) Register(name command.Name, fn Handler) {
	q.mu.Lock()
	q.handlers[name] = fn
	q.mu.Unlock()
}

const laneWorkerConcurrency = 2

// Start launches bounded per-lane worker goroutines (2 per lane) and the periodic scheduled task loop.
func (q *Queue) Start(parentCtx context.Context) {
	q.mu.Lock()
	if q.started {
		q.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parentCtx)
	q.cancel = cancel
	q.started = true
	q.mu.Unlock()

	lanes := []command.Lane{command.LaneMetadata, command.LaneIndexer, command.LaneLibrary}
	for _, lane := range lanes {
		for range laneWorkerConcurrency {
			q.wg.Go(func() {
				q.runLaneLoop(ctx, lane)
			})
		}
	}
	q.wg.Go(func() {
		q.runSchedulerLoop(ctx)
	})
}

// Shutdown cancels workers and waits for in-flight commands to drain within ctx.
func (q *Queue) Shutdown(ctx context.Context) error {
	q.mu.Lock()
	cancel := q.cancel
	started := q.started
	q.mu.Unlock()

	if !started || cancel == nil {
		return nil
	}

	cancel()
	done := make(chan struct{})
	go func() {
		q.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Enqueue persists a command in SQLite inside a single write transaction (_txlock=immediate)
// so active dedup_key checks are race-free across concurrent callers.
func (q *Queue) Enqueue(ctx context.Context, in EnqueueInput) (*ent.Command, bool, error) {
	lane := laneForCommand(in.Name)
	dedup := in.DedupKey
	if dedup == "" {
		dedup = string(in.Name)
	}

	tx, err := q.store.WriteClient().Tx(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("begin enqueue tx: %w", err)
	}

	existing, err := tx.Command.Query().
		Where(
			command.DedupKeyEQ(dedup),
			command.StatusIn(command.StatusQueued, command.StatusStarted),
		).
		First(ctx)
	if err == nil {
		_ = tx.Rollback()
		return existing, false, nil
	}
	if !ent.IsNotFound(err) {
		_ = tx.Rollback()
		return nil, false, fmt.Errorf("check command dedup %q: %w", dedup, err)
	}

	created, err := tx.Command.Create().
		SetName(in.Name).
		SetLane(lane).
		SetDedupKey(dedup).
		SetBodyJSON(in.Body).
		SetStatus(command.StatusQueued).
		Save(ctx)
	if err != nil {
		_ = tx.Rollback()
		return nil, false, fmt.Errorf("enqueue command %s: %w", in.Name, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("commit enqueue tx: %w", err)
	}

	q.signalLane(lane)
	return created, true, nil
}

// RunTaskNow enqueues a named ScheduledTask immediately (used by System -> Tasks "Run Now").
func (q *Queue) RunTaskNow(ctx context.Context, taskName string) (*ent.Command, bool, error) {
	name, err := ParseCommandName(taskName)
	if err != nil {
		return nil, false, err
	}

	return q.Enqueue(ctx, EnqueueInput{
		Name:     name,
		DedupKey: "task:" + string(name),
	})
}

// ListScheduledTasks returns all configured periodic tasks ordered by name.
func (q *Queue) ListScheduledTasks(ctx context.Context) ([]*ent.ScheduledTask, error) {
	return q.store.ReadClient().ScheduledTask.Query().
		Order(ent.Asc(scheduledtask.FieldName)).
		All(ctx)
}

// ListRecentCommands returns the most recent commands (newest first) for System -> Tasks.
func (q *Queue) ListRecentCommands(ctx context.Context, limit int) ([]*ent.Command, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	return q.store.ReadClient().Command.Query().
		Order(ent.Desc(command.FieldCreatedAt)).
		Limit(limit).
		All(ctx)
}

// HasActiveCommands reports whether any command is currently queued or started (drives HTMX live polling).
func (q *Queue) HasActiveCommands(ctx context.Context) bool {
	n, err := q.store.ReadClient().Command.Query().
		Where(command.StatusIn(command.StatusQueued, command.StatusStarted)).
		Count(ctx)

	return err == nil && n > 0
}

// ParseCommandName validates a string against the Command.Name enum.
func ParseCommandName(raw string) (command.Name, error) {
	n := command.Name(raw)
	if err := command.NameValidator(n); err != nil {
		return "", fmt.Errorf("%w: unknown task %q", domain.ErrInvalidInput, raw)
	}

	return n, nil
}

func (q *Queue) signalLane(lane command.Lane) {
	if ch, ok := q.notifyCh[lane]; ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (q *Queue) runLaneLoop(ctx context.Context, lane command.Lane) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	ch := q.notifyCh[lane]
	for {
		q.drainLane(ctx, lane)

		select {
		case <-ctx.Done():
			return
		case <-ch:
		case <-ticker.C:
		}
	}
}

func (q *Queue) drainLane(ctx context.Context, lane command.Lane) {
	for {
		if ctx.Err() != nil {
			return
		}

		cmd, err := q.claimNext(ctx, lane)
		if err != nil {
			if !ent.IsNotFound(err) && ctx.Err() == nil {
				q.logger.Warn("command claim error", slog.String("lane", string(lane)), slog.String("error", err.Error()))
			}
			return
		}

		q.executeCommand(ctx, cmd)
	}
}

func (q *Queue) claimNext(ctx context.Context, lane command.Lane) (*ent.Command, error) {
	tx, err := q.store.WriteClient().Tx(ctx)
	if err != nil {
		return nil, err
	}

	next, err := tx.Command.Query().
		Where(command.LaneEQ(lane), command.StatusEQ(command.StatusQueued)).
		Order(ent.Asc(command.FieldCreatedAt)).
		First(ctx)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}

	now := time.Now().UTC()
	claimed, err := tx.Command.UpdateOneID(next.ID).
		SetStatus(command.StatusStarted).
		SetStartedAt(now).
		Save(ctx)
	if err != nil {
		_ = tx.Rollback()
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return claimed, nil
}

func (q *Queue) executeCommand(ctx context.Context, cmd *ent.Command) {
	start := time.Now()
	q.mu.RLock()
	fn := q.handlers[cmd.Name]
	q.mu.RUnlock()

	var (
		msg string
		err error
	)
	if fn == nil {
		msg = "Completed (no-op handler)"
	} else {
		msg, err = fn(ctx, cmd)
	}

	dur := time.Since(start)
	ended := time.Now().UTC()

	status := command.StatusCompleted
	if err != nil {
		if ctx.Err() != nil {
			status = command.StatusAborted
		} else {
			status = command.StatusFailed
		}
		msg = err.Error()
		q.logger.Warn("command failed", slog.String("command", string(cmd.Name)), slog.String("id", cmd.ID.String()), slog.String("error", err.Error()))
	}

	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	if _, uErr := q.store.WriteClient().Command.UpdateOneID(cmd.ID).
		SetStatus(status).
		SetMessage(msg).
		SetEndedAt(ended).
		Save(writeCtx); uErr != nil {
		q.logger.Warn("failed updating command status", slog.String("id", cmd.ID.String()), slog.String("error", uErr.Error()))
	}

	q.recordTaskExecution(writeCtx, cmd.Name, ended, dur)
}

func (q *Queue) recordTaskExecution(ctx context.Context, name command.Name, ranAt time.Time, dur time.Duration) {
	task, err := q.store.ReadClient().ScheduledTask.Query().
		Where(scheduledtask.NameEQ(string(name))).
		Only(ctx)
	if err != nil {
		return
	}

	nextRun := ranAt.Add(time.Duration(task.IntervalMinutes) * time.Minute)
	_, _ = q.store.WriteClient().ScheduledTask.UpdateOneID(task.ID).
		SetLastExecutionAt(ranAt).
		SetLastDurationMs(dur.Milliseconds()).
		SetNextExecutionAt(nextRun).
		Save(ctx)
}

func (q *Queue) runSchedulerLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			q.enqueueDueTasks(ctx)
		}
	}
}

func (q *Queue) enqueueDueTasks(ctx context.Context) {
	now := time.Now().UTC()
	tasks, err := q.store.ReadClient().ScheduledTask.Query().
		Where(scheduledtask.NextExecutionAtLTE(now)).
		All(ctx)
	if err != nil {
		return
	}

	for _, t := range tasks {
		cmdName, pErr := ParseCommandName(t.Name)
		if pErr != nil {
			continue
		}
		_, _, _ = q.Enqueue(ctx, EnqueueInput{
			Name:     cmdName,
			DedupKey: "task:" + t.Name,
		})
	}
}

func (q *Queue) abortInterruptedCommands(ctx context.Context) error {
	now := time.Now().UTC()
	_, err := q.store.WriteClient().Command.Update().
		Where(command.StatusEQ(command.StatusStarted)).
		SetStatus(command.StatusAborted).
		SetMessage("Aborted on restart").
		SetEndedAt(now).
		Save(ctx)
	if err != nil {
		return fmt.Errorf("abort interrupted commands: %w", err)
	}

	return nil
}

func (q *Queue) seedScheduledTasks(ctx context.Context) error {
	now := time.Now().UTC()
	for _, def := range defaultScheduledTasks {
		exists, err := q.store.ReadClient().ScheduledTask.Query().
			Where(scheduledtask.NameEQ(string(def.name))).
			Exist(ctx)
		if err != nil {
			return fmt.Errorf("check scheduled task %s: %w", def.name, err)
		}
		if exists {
			continue
		}

		nextRun := now.Add(time.Duration(def.intervalMinutes) * time.Minute)
		if _, err := q.store.WriteClient().ScheduledTask.Create().
			SetID(uuid.Must(uuid.NewV7())).
			SetName(string(def.name)).
			SetIntervalMinutes(def.intervalMinutes).
			SetNextExecutionAt(nextRun).
			Save(ctx); err != nil {
			return fmt.Errorf("seed scheduled task %s: %w", def.name, err)
		}
	}

	return nil
}

func laneForCommand(name command.Name) command.Lane {
	switch name {
	case command.NameRefreshSeries:
		return command.LaneMetadata
	case command.NameRssSync, command.NameSeriesSearch, command.NameChapterSearch, command.NameVolumeSearch, command.NameSyncDefinitions:
		return command.LaneIndexer
	case command.NameDiskScan, command.NameLibraryImport, command.NameBackupDatabase, command.NameCheckHealth, command.NameHousekeeping:
		return command.LaneLibrary
	default:
		return command.LaneLibrary
	}
}
