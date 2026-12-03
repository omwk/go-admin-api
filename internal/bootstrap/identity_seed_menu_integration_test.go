package bootstrap

import (
	"testing"

	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
)

func TestSeedMenuIntegrationUpgradeAndIdempotency(t *testing.T) {
	// BE-IDN-012 §3.2/6: upgrade the old catalog without replacing existing IDs.
	f := newAdminFixture(t)
	removeNewSeedMenus(t, f)
	before := seedMenuRows(t, f.identityFixture, 1)
	require.Len(t, before, 21)
	crm := before["/crm"]
	require.NoError(t, f.database.Exec(f.ctx, `UPDATE sys_menu SET name='old', type='menu',
		component='old', redirect='/old', icon='old', sort=99, visible=false, keep_alive=true,
		permission_code=?, parent_id=? WHERE tenant_id=1 AND id=?`, permission.SystemUserList, before["/system"].ID, crm.ID))
	require.NoError(t, SeedIdentity(f.ctx, f.database, f.password))
	after := seedMenuRows(t, f.identityFixture, 1)
	require.Len(t, after, 42)
	require.Equal(t, crm.ID, after["/crm"].ID)
	crm.Sort = 4
	require.Equal(t, crm, after["/crm"], "all code-owned fields, including nil/false, must be restored")
	for path, old := range before {
		require.Equal(t, old.ID, after[path].ID, "seed must retain IDs and grants for %s", path)
	}
	assertSeedMenuGraph(t, after)
	require.NoError(t, SeedIdentity(f.ctx, f.database, f.password))
	require.Equal(t, after, seedMenuRows(t, f.identityFixture, 1))
	t.Log("menus 21 -> 42 -> 42; stable IDs, updated type/parent/fields, identical second seed")
}

func TestSeedMenuIntegrationPreservesCustomAndForeignMenus(t *testing.T) {
	// BE-IDN-012 §3.7: untouched rows include custom menus, metadata and other tenants.
	f := newAdminFixture(t)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	path, foreignPath := "/custom-report", "/catalog/products"
	custom := model.Menu{TenantID: 1, Name: "custom-report", Type: "menu", Path: &path, Status: "disabled"}
	foreign := model.Menu{TenantID: 2, Name: "foreign-product", Type: "link", Path: &foreignPath, Status: "active", Visible: true}
	require.NoError(t, q.Create(&custom).Error)
	require.NoError(t, q.Create(&foreign).Error)
	require.NoError(t, SeedIdentity(f.ctx, f.database, f.password))
	require.Equal(t, custom, seedMenuRows(t, f.identityFixture, 1)[path])
	require.Equal(t, foreign, seedMenuRows(t, f.identityFixture, 2)[foreignPath])
	t.Log("custom menu and foreign tenant with identical seed path preserved field for field")
}

func TestSeedMenuIntegrationNewTenantNavigationAndPermissions(t *testing.T) {
	// BE-IDN-012 §3.1/3/4/5/8/10: real template provisioning and unchanged HTTP contract.
	f := newTenantFixture(t)
	template := f.template(t, "menu-seed")
	result := f.provision(t, template.ID, "menu-seed-customer")
	tokens, _ := f.accept(t, result, "menu-seed-customer-admin")
	response, navigation := profileRequest(t, f.router, "/api/v1/auth/menus", tokens.AccessToken)
	require.Equal(t, 200, response.Code)
	validateOpenAPIResponse(t, f.contract, "/api/v1/auth/menus", "get", 200, response.Body.Bytes())
	assertSeedMenuGraph(t, seedMenuRows(t, f.identityFixture, result.TenantID))
	paths := []string{}
	for _, root := range navigation.Menus {
		paths = append(paths, *root.Path)
	}
	require.Equal(t, []string{"/system", "/trade", "/catalog", "/crm", "/open-platform", "/integration", "/billing"}, paths)
	system, found := s1bNavigationNode(navigation.Menus, "/system")
	require.True(t, found)
	for _, path := range []string{"/system/dicts", "/system/settings", "/system/tenants"} {
		_, found := s1bNavigationNode(system.Children, path)
		require.True(t, found, path)
	}
	catalog, found := s1bNavigationNode(navigation.Menus, "/catalog")
	require.True(t, found)
	require.Len(t, catalog.Children, 1)
	require.Equal(t, "/catalog/products", *catalog.Children[0].Path)
	require.Len(t, catalog.Children[0].Children, 1)
	require.Equal(t, "/catalog/products/:id", *catalog.Children[0].Children[0].Path)
	require.False(t, catalog.Children[0].Children[0].Visible, "hidden detail remains a route, not a sidebar entry")
	tenants, found := s1bNavigationNode(system.Children, "/system/tenants")
	require.True(t, found)
	require.Len(t, tenants.Children, 2)
	for _, child := range tenants.Children {
		require.False(t, child.Visible, "template routes remain hidden in the sidebar")
	}
	assertSeedMenuPermissionFilter(t, f)
	t.Logf("new tenant=%d: root order %v; hidden routes projected with visible=false; OpenAPI valid", result.TenantID, paths)
}

func TestSeedIntegrationMenusVisibilityAndPermissions(t *testing.T) {
	// BE-IDN-039 §2: exercise the menu tree through the authenticated HTTP route.
	f := newAdminFixture(t)
	const rootPath = "/integration"
	const callsPath = "/integration/calls"
	const menusURL = "/api/v1/auth/menus"
	paths := []string{"/integration/definitions", "/integration/endpoints", callsPath}
	names := []string{"接入定义", "端点", "调用日志"}
	w, navigation := profileRequest(t, f.router, menusURL, f.bearer)
	require.Equal(t, 200, w.Code)
	require.True(t, navigation.User.IsSuper)
	root, found := s1bNavigationNode(navigation.Menus, rootPath)
	require.True(t, found)
	require.Equal(t, "接入管理", root.Name)
	require.Equal(t, "dir", root.Type)
	require.Equal(t, 6, root.Sort)
	require.True(t, root.Visible)
	require.Len(t, root.Children, len(paths))
	for i, child := range root.Children {
		require.Equal(t, paths[i], *child.Path)
		require.Equal(t, names[i], child.Name)
		require.Equal(t, i+1, child.Sort)
		require.True(t, child.Visible)
	}
	t.Logf("GET %s super admin: %s (sort %d), children %v (sort 1/2/3)", menusURL, root.Name, root.Sort, paths)

	tenantID := navigation.User.TenantID
	rows := seedMenuRows(t, f.identityFixture, tenantID)
	role := createAdminRole(t, f, "integration-reader")
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	for _, path := range append([]string{rootPath}, paths...) {
		require.NoError(t, q.Create(&model.RoleMenu{TenantID: tenantID, RoleID: role.ID, MenuID: rows[path].ID}).Error)
	}
	require.NoError(t, q.Create(&model.UserRole{TenantID: tenantID, UserID: f.user.ID, RoleID: role.ID}).Error)
	bearer := f.login(t).AccessToken
	w, navigation = profileRequest(t, f.router, menusURL, bearer)
	require.Equal(t, 200, w.Code)
	require.NotContains(t, navigation.Permissions, permission.IntegrationList)
	require.NotContains(t, navigation.Permissions, permission.IntegrationCallRead)
	root, found = s1bNavigationNode(navigation.Menus, rootPath)
	require.True(t, found)
	require.Empty(t, root.Children)
	t.Logf("GET %s with menu grants and neither permission: %d children", menusURL, len(root.Children))

	var callRead model.Permission
	require.NoError(t, q.Select("id").Where("tenant_id = ? AND code = ?", tenantID, permission.IntegrationCallRead).Take(&callRead).Error)
	require.NoError(t, q.Create(&model.RolePermission{TenantID: tenantID, RoleID: role.ID, PermissionID: callRead.ID}).Error)
	w, navigation = profileRequest(t, f.router, menusURL, bearer)
	require.Equal(t, 200, w.Code)
	require.Contains(t, navigation.Permissions, permission.IntegrationCallRead)
	require.NotContains(t, navigation.Permissions, permission.IntegrationList)
	root, found = s1bNavigationNode(navigation.Menus, rootPath)
	require.True(t, found)
	require.Len(t, root.Children, 1)
	require.Equal(t, callsPath, *root.Children[0].Path)
	t.Logf("GET %s with only %s: %s", menusURL, permission.IntegrationCallRead, *root.Children[0].Path)
}

func assertSeedMenuPermissionFilter(t *testing.T, f *tenantFixture) {
	t.Helper()
	// The built-in operator has order grants and no product permission or menu grant.
	assignProfileRole(t, f.identityFixture, identity.OperatorRoleCode)
	response, menus := profileRequest(t, f.router, "/api/v1/auth/menus", f.login(t).AccessToken)
	require.Equal(t, 200, response.Code)
	require.NotContains(t, menus.Permissions, permission.ProductSPUList)
	_, found := s1bNavigationNode(menus.Menus, "/catalog")
	if found {
		catalog, _ := s1bNavigationNode(menus.Menus, "/catalog")
		_, found = s1bNavigationNode(catalog.Children, "/catalog/products")
	}
	require.False(t, found, "unprivileged user must not receive product page")
}

func removeNewSeedMenus(t *testing.T, f *adminFixture) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	paths := []string{"/catalog", "/catalog/products", "/catalog/products/:id", "/system/dicts", "/system/settings",
		"/system/tenants/templates", "/system/tenants/templates/:id", "/system/storage", "/system/files",
		"/open-platform", "/open-platform/clients", "/open-platform/routes", "/open-platform/calls", "/open-platform/usage",
		"/integration", "/integration/definitions", "/integration/endpoints", "/integration/calls",
		"/billing", "/billing/wallets", "/billing/codes"}
	var ids []int64
	require.NoError(t, q.Model(&model.Menu{}).Where("tenant_id=1 AND path IN ?", paths).Pluck("id", &ids).Error)
	if len(ids) > 0 {
		require.NoError(t, q.Where("tenant_id=1 AND menu_id IN ?", ids).Delete(&model.RoleMenu{}).Error)
		require.NoError(t, q.Where("tenant_id=1 AND id IN ?", ids).Delete(&model.Menu{}).Error)
	}
}

func seedMenuRows(t *testing.T, f *identityFixture, tenant int64) map[string]model.Menu {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var rows []model.Menu
	require.NoError(t, q.Select(adminMenuColumns).Where("tenant_id=?", tenant).Order("id").Find(&rows).Error)
	result := make(map[string]model.Menu, len(rows))
	for _, row := range rows {
		require.NotNil(t, row.Path)
		require.NotContains(t, result, *row.Path, "duplicate path")
		result[*row.Path] = row
	}
	return result
}

func assertSeedMenuGraph(t *testing.T, rows map[string]model.Menu) {
	t.Helper()
	for i, path := range []string{"/system", "/trade", "/catalog", "/crm", "/open-platform", "/integration", "/billing"} {
		require.Equal(t, "dir", rows[path].Type)
		require.Equal(t, i+1, rows[path].Sort)
	}
	for _, pair := range [][2]string{{"/system/dicts", "/system"}, {"/system/settings", "/system"},
		{"/catalog/products", "/catalog"}, {"/catalog/products/:id", "/catalog/products"},
		{"/system/tenants/templates", "/system/tenants"}, {"/system/tenants/templates/:id", "/system/tenants"},
		{"/billing/wallets", "/billing"}, {"/billing/codes", "/billing"}} {
		require.Contains(t, rows, pair[0])
		require.Equal(t, rows[pair[1]].ID, rows[pair[0]].ParentID)
	}
	for _, path := range []string{"/catalog/products/:id", "/system/tenants/templates", "/system/tenants/templates/:id"} {
		require.False(t, rows[path].Visible, path)
	}
}
