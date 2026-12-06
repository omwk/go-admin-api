package bootstrap

import (
	"context"
	"errors"

	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/omwk/go-admin-api/internal/modules/identity/repo"
	"github.com/omwk/go-admin-api/internal/modules/identity/scope"
	"gorm.io/gorm/clause"
)

func (s *seedStore) SyncPermissions(ctx context.Context, tenant int64, rows []model.Permission) (int, error) {
	if _, err := scope.Query("Seed.SyncPermissions"); err != nil {
		return 0, err
	}
	if tenant <= 0 {
		return 0, errors.New("seed tenant is required")
	}
	q, cancel := s.query(ctx)
	defer cancel()
	for i := range rows {
		if err := permission.Validate(rows[i].Module, rows[i].Code); err != nil {
			return 0, err
		}
		if err := permission.Registered(rows[i].Code); err != nil {
			return 0, err
		}
		rows[i].TenantID = tenant
	}
	if len(rows) == 0 {
		return 0, nil
	}
	result := q.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "code"}},
		DoNothing: true,
	}).CreateInBatches(rows, 500)
	return int(result.RowsAffected), result.Error
}

func (s *seedStore) SyncMenus(ctx context.Context, tenant int64, rows []repo.SeedMenu) (int, error) {
	if _, err := scope.Query("Seed.SyncMenus"); err != nil {
		return 0, err
	}
	if tenant <= 0 {
		return 0, errors.New("seed tenant is required")
	}
	q, cancel := s.query(ctx)
	defer cancel()
	type menuPath struct {
		ID   int64
		Path string
	}
	var existingRows []menuPath
	if err := q.Model(&model.Menu{}).Select("id, path").Where("tenant_id = ?", tenant).Find(&existingRows).Error; err != nil {
		return 0, err
	}
	ids := make(map[string]int64, len(existingRows)+len(rows))
	for _, row := range existingRows {
		ids[row.Path] = row.ID
	}
	added := 0
	for _, item := range rows {
		row := item.Row
		if row.Path == nil || *row.Path == "" {
			return added, errors.New("seed menu path is required")
		}
		path := *row.Path
		if _, exists := ids[path]; exists {
			continue
		}
		row.ID, row.TenantID = 0, tenant
		if item.ParentPath != "" {
			parentID, exists := ids[item.ParentPath]
			if !exists {
				return added, errors.New("seed menu parent must precede child")
			}
			row.ParentID = parentID
		}
		if err := q.Create(&row).Error; err != nil {
			return added, err
		}
		added++
		ids[path] = row.ID
	}
	return added, nil
}
