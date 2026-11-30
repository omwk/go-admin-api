package bootstrap

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type integrationSeedCounts struct {
	Menus           int64
	RoleMenus       int64
	Permissions     int64
	RolePermissions int64
}

func TestSeedMigrationIntegrationRollbackAndRestore(t *testing.T) {
	f := newIdentityFixture(t)
	latest := latestBootstrapMigration(t)
	state, err := f.database.Migrate(f.ctx, "version")
	require.NoError(t, err)
	require.Equal(t, db.MigrationVersion{Version: latest}, state)
	require.NoError(t, SeedIdentity(f.ctx, f.database, f.password))
	ensureIntegrationRollbackMenuGrant(t, f)

	version43Codes := []string{permission.IntegrationCallRead}
	version42Codes := []string{permission.IntegrationList, permission.IntegrationManage, permission.IntegrationDebug}
	allCodes := append(version42Codes, version43Codes...)
	seeded := countIntegrationSeedRows(t, f, allCodes)
	require.Positive(t, seeded.Permissions)
	require.Positive(t, seeded.RolePermissions)
	require.GreaterOrEqual(t, seeded.Menus, int64(1))
	require.GreaterOrEqual(t, seeded.RoleMenus, int64(1))

	migrationAt(f.ctx, t, f.database, 43)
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
	require.Equal(t, db.MigrationVersion{Version: latest}, state)
	require.NoError(t, SeedIdentity(f.ctx, f.database, f.password))
	restored := countIntegrationSeedRows(t, f, allCodes)
	require.Equal(t, seeded.Permissions, restored.Permissions)
	require.Equal(t, seeded.RolePermissions, restored.RolePermissions)
	t.Logf("migration chain from %d through 43->42->41 back to %d; restored counts sys_menu=%d sys_role_menu=%d sys_permission=%d sys_role_permission=%d",
		latest, state.Version, restored.Menus, restored.RoleMenus, restored.Permissions, restored.RolePermissions)
}

func ensureIntegrationRollbackMenuGrant(t *testing.T, f *identityFixture) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	tenantID := f.user.TenantID

	var role model.Role
	err := q.Where("tenant_id = ? AND code = ?", tenantID, identity.SuperAdminRoleCode).Take(&role).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		role = model.Role{TenantID: tenantID, Code: identity.SuperAdminRoleCode, Name: "超级管理员", DataScope: "all", Status: "active"}
		require.NoError(t, q.Create(&role).Error)
	} else {
		require.NoError(t, err)
	}

	code := permission.IntegrationCallRead
	var menu model.Menu
	err = q.Where("tenant_id = ? AND permission_code = ?", tenantID, code).Order("id").Take(&menu).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		path := "/integration/rollback-fixture"
		menu = model.Menu{
			TenantID: tenantID, Name: "Rollback fixture", Type: "menu", Path: &path,
			PermissionCode: &code, Status: "active", Meta: json.RawMessage(`{}`),
		}
		require.NoError(t, q.Create(&menu).Error)
	} else {
		require.NoError(t, err)
	}

	grant := model.RoleMenu{TenantID: tenantID, RoleID: role.ID, MenuID: menu.ID}
	require.NoError(t, q.Clauses(clause.OnConflict{DoNothing: true}).Create(&grant).Error)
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
