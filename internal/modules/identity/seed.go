package identity

import (
	"context"
	"errors"

	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/omwk/go-admin-api/internal/modules/identity/pwd"
	"github.com/omwk/go-admin-api/internal/modules/identity/repo"
)

// Stable names used only by the minimum initialization catalog.
const (
	SuperAdminRoleCode = "super_admin"
	OperatorRoleCode   = "operator"
	SalesRoleCode      = "sales"
	SeedAdminUsername  = "admin"
	SeedDepartmentName = "根部门"
)

// SeedService owns the initialization transaction and dependency order.
type SeedService struct{ store repo.Seed }

// CatalogSyncResult reports catalog rows added for one tenant.
type CatalogSyncResult struct {
	TenantID         int64 `json:"tenant_id"`
	MenusAdded       int   `json:"menus_added"`
	PermissionsAdded int   `json:"permissions_added"`
}

// NewSeedService accepts the dedicated bootstrap seed adapter.
func NewSeedService(store repo.Seed) (*SeedService, error) {
	if store == nil {
		return nil, errors.New("seed store is required")
	}
	return &SeedService{store: store}, nil
}

// Run hashes the environment password outside the transaction, preserving existing accounts.
func (s *SeedService) Run(ctx context.Context, tenant int64, password string) error {
	if tenant <= 0 || password == "" {
		return errors.New("seed tenant and CH_SEED_ADMIN_PASSWORD are required")
	}
	hash, err := pwd.Hash(password)
	if err != nil {
		return err
	}
	permissions, err := seedPermissions()
	if err != nil {
		return err
	}
	return s.store.Transaction(ctx, func(ctx context.Context) error {
		if err := s.store.LockSeed(ctx, tenant); err != nil {
			return err
		}
		if err := s.store.SeedPermissions(ctx, tenant, permissions); err != nil {
			return err
		}
		if err := s.store.SeedMenus(ctx, tenant, seedMenus()); err != nil {
			return err
		}
		if err := s.store.SeedRoles(ctx, tenant, seedRoles()); err != nil {
			return err
		}
		return s.store.SeedAdmin(ctx, tenant, repo.AdminSeed{Username: SeedAdminUsername, DepartmentName: SeedDepartmentName, RoleCode: SuperAdminRoleCode, PasswordHash: hash})
	})
}

// SyncCatalog inserts missing catalog menus and permissions without changing tenant data.
func (s *SeedService) SyncCatalog(ctx context.Context, tenant int64) (CatalogSyncResult, error) {
	if tenant <= 0 {
		return CatalogSyncResult{}, errors.New("seed tenant is required")
	}
	permissions, err := seedPermissions()
	if err != nil {
		return CatalogSyncResult{}, err
	}
	result := CatalogSyncResult{TenantID: tenant}
	err = s.store.Transaction(ctx, func(ctx context.Context) error {
		if err := s.store.LockSeed(ctx, tenant); err != nil {
			return err
		}
		var err error
		result.PermissionsAdded, err = s.store.SyncPermissions(ctx, tenant, permissions)
		if err != nil {
			return err
		}
		result.MenusAdded, err = s.store.SyncMenus(ctx, tenant, seedMenus())
		return err
	})
	if err != nil {
		return CatalogSyncResult{}, err
	}
	return result, nil
}

func seedPermissions() ([]model.Permission, error) {
	items := permission.All()
	permissions := make([]model.Permission, 0, len(items))
	for _, item := range items {
		if err := permission.Validate(item.Module, item.Code); err != nil {
			return nil, err
		}
		permissions = append(permissions, model.Permission{Code: item.Code, Name: item.Name, Module: item.Module, Type: item.Type})
	}
	return permissions, nil
}
