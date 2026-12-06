package bootstrap

import (
	"encoding/json"
	"testing"

	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIdentityCatalogSyncIntegrationFillsWithoutReplacingTenantRows(t *testing.T) {
	f := newAdminFixture(t)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	tenant := model.Tenant{ID: 26}
	require.NoError(t, q.Exec("INSERT INTO tenant (id, code, name, status) OVERRIDING SYSTEM VALUE VALUES (26, 'catalog-sync-26', 'Catalog sync tenant', 'active')").Error)

	billingPath, customPath := "/billing", "/tenant-custom"
	billing := model.Menu{TenantID: tenant.ID, Name: "计费管理", Type: "dir", Path: &billingPath, Status: "active", Visible: true}
	custom := model.Menu{TenantID: tenant.ID, Name: "租户自建菜单", Type: "menu", Path: &customPath, Status: "active", Visible: true}
	require.NoError(t, q.Create(&billing).Error)
	require.NoError(t, q.Model(&model.Menu{}).Where("tenant_id = ? AND id = ?", tenant.ID, billing.ID).Update("name", "手动名称").Error)
	require.Equal(t, "手动名称", menuNameByPath(t, q, tenant.ID, billingPath))
	require.NoError(t, q.Create(&custom).Error)
	manualPermission := model.Permission{TenantID: tenant.ID, Code: permission.BillingWalletList, Name: "租户权限名称", Module: "billing", Type: "api"}
	require.NoError(t, q.Create(&manualPermission).Error)

	menusBefore := tenantRowCount(t, q, &model.Menu{}, tenant.ID)
	permissionsBefore := tenantRowCount(t, q, &model.Permission{}, tenant.ID)
	first, err := SyncTenantCatalog(f.ctx, f.database, tenant.ID)
	require.NoError(t, err)
	menusAfter := tenantRowCount(t, q, &model.Menu{}, tenant.ID)
	permissionsAfter := tenantRowCount(t, q, &model.Permission{}, tenant.ID)
	require.Equal(t, first.MenusAdded, menusAfter-menusBefore)
	require.Equal(t, first.PermissionsAdded, permissionsAfter-permissionsBefore)
	require.Equal(t, "手动名称", menuNameByPath(t, q, tenant.ID, billingPath))
	require.Equal(t, "租户自建菜单", menuNameByPath(t, q, tenant.ID, customPath))
	require.Equal(t, "租户权限名称", permissionNameByCode(t, q, tenant.ID, permission.BillingWalletList))
	for _, path := range []string{"/billing/wallets", "/billing/codes", "/integration", "/integration/definitions", "/open-platform"} {
		require.NotEmpty(t, menuIDByPath(t, q, tenant.ID, path), path)
	}

	second, err := SyncTenantCatalog(f.ctx, f.database, tenant.ID)
	require.NoError(t, err)
	require.Zero(t, second.MenusAdded)
	require.Zero(t, second.PermissionsAdded)
	require.Equal(t, menusAfter, tenantRowCount(t, q, &model.Menu{}, tenant.ID))
	require.Equal(t, permissionsAfter, tenantRowCount(t, q, &model.Permission{}, tenant.ID))
	t.Logf("tenant=26 menus %d -> %d (+%d), permissions %d -> %d (+%d); rerun added 0/0; modified and custom rows preserved", menusBefore, menusAfter, first.MenusAdded, permissionsBefore, permissionsAfter, first.PermissionsAdded)
}

func TestIdentityCatalogSyncIntegrationRoleEditorSeesBillingMenus(t *testing.T) {
	f := newTenantFixture(t)
	template := f.template(t, "role-editor")
	require.NoError(t, f.database.Exec(f.ctx, "SELECT setval(pg_get_serial_sequence('tenant', 'id'), 25)"))
	result := f.provision(t, template.ID, "role-editor-tenant")
	require.EqualValues(t, 26, result.TenantID)
	tokens, _ := f.accept(t, result, "role-editor-tenant-admin")
	f.bearer = tokens.AccessToken
	require.NoError(t, f.database.Exec(f.ctx, "DELETE FROM sys_role_menu WHERE tenant_id=26 AND menu_id IN (SELECT id FROM sys_menu WHERE tenant_id=26 AND path LIKE '/billing/%')"))
	require.NoError(t, f.database.Exec(f.ctx, "DELETE FROM sys_menu WHERE tenant_id=26 AND path LIKE '/billing/%'"))
	response, envelope := adminRequest(t, f.adminFixture, "GET", "/menus", nil, "")
	require.Equal(t, 200, response.Code)
	require.NotContains(t, string(envelope.Data), "/billing/codes")
	q, cancel := f.database.WithContext(f.ctx)
	before := tenantRowCount(t, q, &model.RoleMenu{}, 26)
	cancel()
	_, err := SyncTenantCatalog(f.ctx, f.database, 26)
	require.NoError(t, err)
	q, cancel = f.database.WithContext(f.ctx)
	defer cancel()
	after := tenantRowCount(t, q, &model.RoleMenu{}, 26)
	require.Equal(t, before, after, "catalog sync must not grant menus to roles")
	response, envelope = adminRequest(t, f.adminFixture, "GET", "/menus", nil, "")
	require.Equal(t, 200, response.Code)
	var menus []identity.AdminMenu
	require.NoError(t, json.Unmarshal(envelope.Data, &menus))
	require.True(t, adminMenuTreeHasPath(menus, "/billing/codes"))
	t.Log("tenant=26 role editor GET /api/v1/admin/menus includes /billing/codes without changing role grants")
}

func TestIdentityCatalogSyncIntegrationOldTemplateGetsMissingCatalog(t *testing.T) {
	f := newTenantFixture(t)
	template := f.template(t, "old-catalog")
	require.NoError(t, f.database.Exec(f.ctx, "UPDATE tenant_template SET menus='[]', permissions='[]', roles='[]' WHERE id=?", template.ID))
	result := f.provision(t, template.ID, "old-catalog-tenant")
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	require.NotZero(t, menuIDByPath(t, q, result.TenantID, "/billing/codes"))
	require.NotZero(t, menuIDByPath(t, q, result.TenantID, "/integration/endpoints"))
	require.Equal(t, len(permission.All()), tenantRowCount(t, q, &model.Permission{}, result.TenantID))
	require.Zero(t, tenantRowCount(t, q, &model.RoleMenu{}, result.TenantID))
	require.Zero(t, tenantRowCount(t, q, &model.RolePermission{}, result.TenantID))
	t.Log("provisioned from a template without menu/permission rows; current billing and integration menus and permissions inserted")
}

func adminMenuTreeHasPath(rows []identity.AdminMenu, path string) bool {
	for _, row := range rows {
		if row.Path != nil && *row.Path == path || adminMenuTreeHasPath(row.Children, path) {
			return true
		}
	}
	return false
}

func tenantRowCount(t *testing.T, q *gorm.DB, table any, tenant int64) int {
	t.Helper()
	var count int64
	require.NoError(t, q.Model(table).Where("tenant_id = ?", tenant).Count(&count).Error)
	return int(count)
}

func menuNameByPath(t *testing.T, q *gorm.DB, tenant int64, path string) string {
	t.Helper()
	var menu model.Menu
	require.NoError(t, q.Select("name").Where("tenant_id = ? AND path = ?", tenant, path).Take(&menu).Error)
	return menu.Name
}

func menuIDByPath(t *testing.T, q *gorm.DB, tenant int64, path string) int64 {
	t.Helper()
	var menu model.Menu
	require.NoError(t, q.Select("id").Where("tenant_id = ? AND path = ?", tenant, path).Take(&menu).Error)
	return menu.ID
}

func permissionNameByCode(t *testing.T, q *gorm.DB, tenant int64, code string) string {
	t.Helper()
	var permission model.Permission
	require.NoError(t, q.Select("name").Where("tenant_id = ? AND code = ?", tenant, code).Take(&permission).Error)
	return permission.Name
}
