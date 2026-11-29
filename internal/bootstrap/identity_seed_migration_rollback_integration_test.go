package bootstrap

import (
	"testing"

	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
)

type integrationSeedCounts struct {
	Menus           int64
	RoleMenus       int64
	Permissions     int64
	RolePermissions int64
}

func TestSeedMigrationIntegrationRollbackAndRestore(t *testing.T) {
	f := newIdentityFixture(t)
	state, err := f.database.Migrate(f.ctx, "version")
	require.NoError(t, err)
	require.Equal(t, db.MigrationVersion{Version: 43}, state)
	require.NoError(t, SeedIdentity(f.ctx, f.database, f.password))

	version43Codes := []string{permission.IntegrationCallRead}
	version42Codes := []string{permission.IntegrationList, permission.IntegrationManage, permission.IntegrationDebug}
	allCodes := append(version42Codes, version43Codes...)
	seeded := countIntegrationSeedRows(t, f, allCodes)
	require.Positive(t, seeded.Menus)
	require.Positive(t, seeded.RoleMenus)
	require.Positive(t, seeded.Permissions)
	require.Positive(t, seeded.RolePermissions)

	state, err = f.database.Migrate(f.ctx, "down")
	require.NoError(t, err)
	require.Equal(t, db.MigrationVersion{Version: 42}, state)
	t.Logf("migrate down 43->42: state=%+v exit_code=0", state)
	version43Residue := countIntegrationSeedRows(t, f, version43Codes)
	require.Equal(t, integrationSeedCounts{}, version43Residue)
	t.Logf("after 43->42 %s: %+v", version43Codes[0], version43Residue)

	state, err = f.database.Migrate(f.ctx, "down")
	require.NoError(t, err)
	require.Equal(t, db.MigrationVersion{Version: 41}, state)
	t.Logf("migrate down 42->41: state=%+v exit_code=0", state)
	version42Residue := countIntegrationSeedRows(t, f, allCodes)
	require.Equal(t, integrationSeedCounts{}, version42Residue)
	t.Logf("after 42->41 four-table residue counts: sys_menu=%d sys_role_menu=%d sys_permission=%d sys_role_permission=%d",
		version42Residue.Menus, version42Residue.RoleMenus, version42Residue.Permissions, version42Residue.RolePermissions)

	state, err = f.database.Migrate(f.ctx, "up")
	require.NoError(t, err)
	require.False(t, state.Dirty)
	require.NoError(t, SeedIdentity(f.ctx, f.database, f.password))
	require.Equal(t, seeded, countIntegrationSeedRows(t, f, allCodes))
	t.Logf("full migration chain 43->42->41->43: final=%+v; restored counts sys_menu=%d sys_role_menu=%d sys_permission=%d sys_role_permission=%d",
		state, seeded.Menus, seeded.RoleMenus, seeded.Permissions, seeded.RolePermissions)
}

func countIntegrationSeedRows(t *testing.T, f *identityFixture, codes []string) integrationSeedCounts {
	t.Helper()
	var counts integrationSeedCounts
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	require.NoError(t, q.Raw(`SELECT
		(SELECT count(*) FROM sys_menu WHERE permission_code IN ?) AS menus,
		(SELECT count(*) FROM sys_role_menu rm JOIN sys_menu m ON m.id = rm.menu_id WHERE m.permission_code IN ?) AS role_menus,
		(SELECT count(*) FROM sys_permission WHERE code IN ?) AS permissions,
		(SELECT count(*) FROM sys_role_permission rp JOIN sys_permission p ON p.id = rp.permission_id WHERE p.code IN ?) AS role_permissions`,
		codes, codes, codes, codes).Scan(&counts).Error)
	return counts
}
