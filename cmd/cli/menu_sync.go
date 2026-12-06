package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/omwk/go-admin-api/internal/bootstrap"
	"github.com/omwk/go-admin-api/internal/modules/identity"
)

type catalogSyncFunc func(context.Context, int64) (identity.CatalogSyncResult, error)

func menuSync(ctx context.Context, args []string, out io.Writer) (err error) {
	tenant, specified, err := menuSyncTenant(args)
	if err != nil {
		return err
	}
	database, err := openDatabase(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, database.Close()) }()
	tenantIDs := []int64{tenant}
	if !specified {
		tenantIDs, err = bootstrap.ActiveTenantIDs(ctx, database)
		if err != nil {
			return err
		}
	}
	return syncCatalogTenants(ctx, tenantIDs, func(ctx context.Context, tenant int64) (identity.CatalogSyncResult, error) {
		return bootstrap.SyncTenantCatalog(ctx, database, tenant)
	}, out)
}

func menuSyncTenant(args []string) (int64, bool, error) {
	if len(args) == 0 {
		return 0, false, nil
	}
	if len(args) != 2 || args[0] != "--tenant" {
		return 0, false, errors.New("usage: cli menu-sync [--tenant <id>]")
	}
	tenant, err := strconv.ParseInt(args[1], 10, 64)
	if err != nil || tenant <= 0 {
		return 0, false, errors.New("menu-sync tenant must be a positive integer")
	}
	return tenant, true, nil
}

func syncCatalogTenants(ctx context.Context, tenants []int64, syncCatalog catalogSyncFunc, out io.Writer) error {
	failed := []int64{}
	for _, tenant := range tenants {
		result, err := syncCatalog(ctx, tenant)
		if err != nil {
			failed = append(failed, tenant)
			if _, writeErr := fmt.Fprintf(out, "tenant_id=%d status=failed\n", tenant); writeErr != nil {
				return writeErr
			}
			continue
		}
		if _, err := fmt.Fprintf(out, "tenant_id=%d menus_added=%d permissions_added=%d\n", result.TenantID, result.MenusAdded, result.PermissionsAdded); err != nil {
			return err
		}
	}
	if len(failed) == 0 {
		return nil
	}
	ids := make([]string, len(failed))
	for i, tenant := range failed {
		ids[i] = strconv.FormatInt(tenant, 10)
	}
	return fmt.Errorf("catalog sync succeeded=%d failed=%d failed_tenant_ids=%s", len(tenants)-len(failed), len(failed), strings.Join(ids, ","))
}
