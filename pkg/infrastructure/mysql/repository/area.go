package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"dorm/pkg/core/domain/catalog"
)

type AreaRepository struct {
	db *sql.DB
}

func NewAreaRepository(db *sql.DB) *AreaRepository {
	return &AreaRepository{db: db}
}

func (r *AreaRepository) GetAllAreas(ctx context.Context) ([]*catalog.Area, error) {
	const query = `SELECT id, name, floor, group_id FROM area WHERE deleted_at IS NULL ORDER BY floor DESC, name`

	return r.fetchAreas(ctx, query)
}

func (r *AreaRepository) FindByIDs(ctx context.Context, ids []int) ([]*catalog.Area, error) {
	args := make([]any, 0, len(ids))
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			args = append(args, id)
		}
	}
	if len(args) == 0 {
		return nil, nil
	}
	query := `SELECT id, name, floor, group_id FROM area WHERE id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(args)), ",") + `) ORDER BY floor DESC,name`
	return r.fetchAreas(ctx, query, args...)
}

func (r *AreaRepository) fetchAreas(ctx context.Context, query string, args ...any) ([]*catalog.Area, error) {

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var areas []*catalog.Area
	for rows.Next() {
		var id int
		var floor sql.NullInt64
		var name string
		var groupIDBytes []byte

		if err := rows.Scan(&id, &name, &floor, &groupIDBytes); err != nil {
			return nil, err
		}

		var groupID *uuid.UUID
		if len(groupIDBytes) > 0 {
			parsedID, err := uuid.FromBytes(groupIDBytes)
			if err != nil {
				return nil, fmt.Errorf("parse area group id: %w", err)
			}
			tempID := parsedID
			groupID = &tempID
		}

		floorValue := 0
		if floor.Valid {
			floorValue = int(floor.Int64)
		}

		areas = append(areas, catalog.RestoreArea(id, name, floorValue, groupID))
	}
	return areas, rows.Err()
}

func (r *AreaRepository) FindByID(ctx context.Context, id int) (*catalog.Area, error) {
	const query = `SELECT id, name, floor, group_id FROM area WHERE id = ? AND deleted_at IS NULL`

	row := r.db.QueryRowContext(ctx, query, id)

	var areaID int
	var name string
	var floor sql.NullInt64
	var groupIDBytes []byte

	if err := row.Scan(&areaID, &name, &floor, &groupIDBytes); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}

		return nil, fmt.Errorf("find area by id: %w", err)
	}

	return catalog.RestoreArea(areaID, name, int(floor.Int64), areaUUIDPtrFromBytes(groupIDBytes)), nil
}

func (r *AreaRepository) Save(ctx context.Context, area *catalog.Area) error {
	const query = `
		INSERT INTO area (name, floor, group_id)
		VALUES (?, ?, ?)
	`

	var groupID interface{} = nil
	if area.GroupID() != nil {
		groupIDBytes, _ := area.GroupID().MarshalBinary()
		groupID = groupIDBytes
	}

	var floor interface{} = nil
	if area.Floor() != 0 {
		floor = area.Floor()
	}

	if area.ID() > 0 {
		tx, err := r.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin area update: %w", err)
		}
		defer tx.Rollback()

		if err := lockActiveArea(ctx, tx, area.ID()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE area SET name = ?, floor = ?, group_id = ? WHERE id = ? AND deleted_at IS NULL`, area.Name(), floor, groupID, area.ID()); err != nil {
			return fmt.Errorf("update area: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit area update: %w", err)
		}
		return nil
	}

	result, err := r.db.ExecContext(ctx, query, area.Name(), floor, groupID)
	if err != nil {
		return fmt.Errorf("save area: %w", err)
	}

	if area.ID() == 0 {
		insertedID, err := result.LastInsertId()
		if err != nil {
			return fmt.Errorf("load inserted area id: %w", err)
		}
		*area = *catalog.RestoreArea(int(insertedID), area.Name(), area.Floor(), area.GroupID())
	}

	return nil
}

func (r *AreaRepository) Delete(ctx context.Context, id int) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin area deletion: %w", err)
	}
	defer tx.Rollback()

	if err := lockActiveArea(ctx, tx, id); err != nil {
		if errors.Is(err, catalog.ErrAreaNotFound) {
			return nil
		}
		return err
	}

	var taskID []byte
	err = tx.QueryRowContext(ctx, `SELECT id FROM task WHERE area_id = ? AND deleted_at IS NULL LIMIT 1 FOR UPDATE`, id).Scan(&taskID)
	if err == nil {
		return catalog.ErrAreaHasActiveTasks
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("check area tasks: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE area SET deleted_at = NOW() WHERE id = ? AND deleted_at IS NULL`, id); err != nil {
		return fmt.Errorf("delete area: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit area deletion: %w", err)
	}

	return nil
}

func lockActiveArea(ctx context.Context, tx *sql.Tx, id int) error {
	var areaID int
	err := tx.QueryRowContext(ctx, `SELECT id FROM area WHERE id = ? AND deleted_at IS NULL FOR UPDATE`, id).Scan(&areaID)
	if errors.Is(err, sql.ErrNoRows) {
		return catalog.ErrAreaNotFound
	}
	if err != nil {
		return fmt.Errorf("lock area: %w", err)
	}
	return nil
}

func areaUUIDPtrFromBytes(value []byte) *uuid.UUID {
	if len(value) == 0 {
		return nil
	}

	parsedID, _ := uuid.FromBytes(value)
	tempID := parsedID
	return &tempID
}
