package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/stretchr/testify/require"
)

func TestMenuSyncTenantArguments(t *testing.T) {
	tenant, specified, err := menuSyncTenant(nil)
	require.NoError(t, err)
	require.Zero(t, tenant)
	require.False(t, specified)

	tenant, specified, err = menuSyncTenant([]string{"--tenant", "26"})
	require.NoError(t, err)
	require.EqualValues(t, 26, tenant)
	require.True(t, specified)
	for _, args := range [][]string{{"--tenant"}, {"--tenant", "0"}, {"--other", "26"}, {"--tenant", "not-a-number"}} {
		_, _, err := menuSyncTenant(args)
		require.Error(t, err)
	}
}

func TestMenuSyncContinuesAfterTenantFailure(t *testing.T) {
	var output bytes.Buffer
	visited := []int64{}
	err := syncCatalogTenants(context.Background(), []int64{26, 27, 28}, func(_ context.Context, tenant int64) (identity.CatalogSyncResult, error) {
		visited = append(visited, tenant)
		if tenant == 27 {
			return identity.CatalogSyncResult{}, errors.New("database unavailable")
		}
		return identity.CatalogSyncResult{TenantID: tenant, MenusAdded: 2, PermissionsAdded: 3}, nil
	}, &output)
	require.Equal(t, []int64{26, 27, 28}, visited)
	require.ErrorContains(t, err, "27")
	require.Equal(t, "tenant_id=26 menus_added=2 permissions_added=3\ntenant_id=27 status=failed\ntenant_id=28 menus_added=2 permissions_added=3\n", output.String())
}
