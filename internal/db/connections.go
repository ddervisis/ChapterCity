package db

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/ddervisis/ChapterCity/internal/domain"
	"github.com/ddervisis/ChapterCity/internal/ent"
	"github.com/ddervisis/ChapterCity/internal/ent/connection"
	"github.com/ddervisis/ChapterCity/internal/notify"
)

// ConnectionRepository implements notify.Repository using Ent so internal/notify never imports internal/ent.
type ConnectionRepository struct {
	store *Store
}

// NewConnectionRepository constructs an Ent-backed ConnectionRepository for internal/notify.
func NewConnectionRepository(store *Store) *ConnectionRepository {
	return &ConnectionRepository{store: store}
}

// ListConnections returns all saved Connections ordered by name.
func (r *ConnectionRepository) ListConnections(ctx context.Context) ([]notify.ConnectionRecord, error) {
	rows, err := r.store.ReadClient().Connection.Query().
		Order(ent.Asc(connection.FieldName)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return mapConnectionRows(rows), nil
}

// ListEnabledConnections returns all enabled Connections.
func (r *ConnectionRepository) ListEnabledConnections(ctx context.Context) ([]notify.ConnectionRecord, error) {
	rows, err := r.store.ReadClient().Connection.Query().
		Where(connection.EnabledEQ(true)).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return mapConnectionRows(rows), nil
}

// GetConnection fetches a single Connection by ID.
func (r *ConnectionRepository) GetConnection(ctx context.Context, id uuid.UUID) (*notify.ConnectionRecord, error) {
	row, err := r.store.ReadClient().Connection.Get(ctx, id)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: connection not found", domain.ErrNotFound)
		}
		return nil, err
	}
	rec := mapConnectionRow(row)
	return &rec, nil
}

// CreateConnection inserts a new Connection row.
func (r *ConnectionRepository) CreateConnection(ctx context.Context, rec notify.ConnectionRecord) (*notify.ConnectionRecord, error) {
	row, err := r.store.WriteClient().Connection.Create().
		SetName(rec.Name).
		SetKind(connection.Kind(rec.Kind)).
		SetEnabled(rec.Enabled).
		SetOnGrab(rec.OnGrab).
		SetOnImport(rec.OnImport).
		SetOnUpgrade(rec.OnUpgrade).
		SetOnHealthIssue(rec.OnHealthIssue).
		SetConfigJSON(rec.Config).
		SetSecretsEnc(rec.SecretsEnc).
		Save(ctx)
	if err != nil {
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: connection name %q already exists", domain.ErrConflict, rec.Name)
		}
		return nil, fmt.Errorf("create connection: %w", err)
	}
	out := mapConnectionRow(row)
	return &out, nil
}

// UpdateConnection updates an existing Connection row.
func (r *ConnectionRepository) UpdateConnection(ctx context.Context, rec notify.ConnectionRecord) (*notify.ConnectionRecord, error) {
	row, err := r.store.WriteClient().Connection.UpdateOneID(rec.ID).
		SetName(rec.Name).
		SetKind(connection.Kind(rec.Kind)).
		SetEnabled(rec.Enabled).
		SetOnGrab(rec.OnGrab).
		SetOnImport(rec.OnImport).
		SetOnUpgrade(rec.OnUpgrade).
		SetOnHealthIssue(rec.OnHealthIssue).
		SetConfigJSON(rec.Config).
		SetSecretsEnc(rec.SecretsEnc).
		Save(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: connection not found", domain.ErrNotFound)
		}
		if ent.IsConstraintError(err) {
			return nil, fmt.Errorf("%w: connection name %q already exists", domain.ErrConflict, rec.Name)
		}
		return nil, fmt.Errorf("update connection: %w", err)
	}
	out := mapConnectionRow(row)
	return &out, nil
}

// DeleteConnection deletes a Connection by ID.
func (r *ConnectionRepository) DeleteConnection(ctx context.Context, id uuid.UUID) error {
	if err := r.store.WriteClient().Connection.DeleteOneID(id).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return fmt.Errorf("%w: connection not found", domain.ErrNotFound)
		}
		return fmt.Errorf("delete connection: %w", err)
	}
	return nil
}

func mapConnectionRows(rows []*ent.Connection) []notify.ConnectionRecord {
	out := make([]notify.ConnectionRecord, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapConnectionRow(row))
	}
	return out
}

func mapConnectionRow(r *ent.Connection) notify.ConnectionRecord {
	return notify.ConnectionRecord{
		ID:            r.ID,
		Name:          r.Name,
		Kind:          notify.ConnectionKind(r.Kind),
		Enabled:       r.Enabled,
		OnGrab:        r.OnGrab,
		OnImport:      r.OnImport,
		OnUpgrade:     r.OnUpgrade,
		OnHealthIssue: r.OnHealthIssue,
		Config:        r.ConfigJSON,
		SecretsEnc:    r.SecretsEnc,
	}
}
