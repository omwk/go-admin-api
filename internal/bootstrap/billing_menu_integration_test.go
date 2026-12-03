package bootstrap

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSeedBillingMenusIntegrationVisibilityAndPermissions(t *testing.T) {
	f := newAdminFixture(t)
	const menusURL = "/api/v1/auth/menus"
	const rootPath = "/billing"
	pages := []struct{ path, name, component, code string }{
		{"/billing/wallets", "钱包", "billing/wallets/index", permission.BillingWalletList},
		{"/billing/codes", "兑换码", "billing/codes/index", permission.BillingWalletList},
	}
	w, nav := profileRequest(t, f.router, menusURL, f.bearer)
	require.Equal(t, 200, w.Code)
	require.True(t, nav.User.IsSuper)
	root, found := s1bNavigationNode(nav.Menus, rootPath)
	require.True(t, found)
	require.Equal(t, "计费管理", root.Name)
	require.Equal(t, "dir", root.Type)
	require.Equal(t, 7, root.Sort)
	require.True(t, root.Visible)
	require.Len(t, root.Children, len(pages))
	for i, page := range pages {
		child := root.Children[i]
		require.Equal(t, page.path, *child.Path)
		require.Equal(t, page.name, child.Name)
		require.Equal(t, "menu", child.Type)
		require.Equal(t, i+1, child.Sort)
		require.Equal(t, page.code, *child.PermissionCode)
		require.Equal(t, page.component, *child.Component)
		require.True(t, child.Visible)
	}
	t.Logf("#1 GET %s 200: %s > %s, %s", menusURL, root.Name, *root.Children[0].Path, *root.Children[1].Path)

	profiles, err := identity.NewProfileService(newProfileStore(f.database))
	require.NoError(t, err)
	money, err := billing.NewService(&billingStore{database: f.database}, func() time.Time { return f.now })
	require.NoError(t, err)
	require.NoError(t, billing.RegisterAdminRoutes(f.router, f.identityFixture.service, profiles, money, newIdempotencyStore(f.database)))
	rechargeCodeListContract(t)
	tenant := nav.User.TenantID
	rows := seedMenuRows(t, f.identityFixture, tenant)
	role := createAdminRole(t, f, "billing-menu-reader")
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	for _, path := range []string{rootPath, pages[0].path, pages[1].path} {
		require.NoError(t, q.Create(&model.RoleMenu{TenantID: tenant, RoleID: role.ID, MenuID: rows[path].ID}).Error)
	}
	require.NoError(t, q.Create(&model.UserRole{TenantID: tenant, RoleID: role.ID, UserID: f.user.ID}).Error)
	listGrant := grantBillingPermission(t, q, tenant, role.ID, permission.BillingWalletList)
	assertRechargeCodeRole(t, f, menusURL, []string{permission.BillingWalletList}, true, http.StatusOK, http.StatusForbidden, "list-only")

	grantBillingPermission(t, q, tenant, role.ID, permission.BillingWalletRecharge)
	assertRechargeCodeRole(t, f, menusURL, []string{permission.BillingWalletList, permission.BillingWalletRecharge}, true, http.StatusOK, http.StatusCreated, "list-and-recharge")

	require.NoError(t, q.Delete(&listGrant).Error)
	assertRechargeCodeRole(t, f, menusURL, []string{permission.BillingWalletRecharge}, false, http.StatusForbidden, http.StatusCreated, "recharge-only")
}

func grantBillingPermission(t *testing.T, q *gorm.DB, tenant, roleID int64, code string) model.RolePermission {
	t.Helper()
	var permissionRow model.Permission
	require.NoError(t, q.Where("tenant_id = ? AND code = ?", tenant, code).Take(&permissionRow).Error)
	grant := model.RolePermission{TenantID: tenant, RoleID: roleID, PermissionID: permissionRow.ID}
	require.NoError(t, q.Create(&grant).Error)
	return grant
}

func assertRechargeCodeRole(t *testing.T, f *adminFixture, menusURL string, permissionCodes []string, menuVisible bool, getStatus, postStatus int, key string) {
	t.Helper()
	bearer := f.login(t).AccessToken
	w, nav := profileRequest(t, f.router, menusURL, bearer)
	require.Equal(t, http.StatusOK, w.Code)
	require.ElementsMatch(t, permissionCodes, nav.Permissions, key)
	require.Equal(t, menuVisible, menuTreeHasPath(nav.Menus, "/billing/codes"), key)

	request := httptest.NewRequest(http.MethodGet, rechargeCodesContractPath, nil)
	request.Header.Set("Authorization", "Bearer "+bearer)
	w = httptest.NewRecorder()
	f.router.ServeHTTP(w, request)
	require.Equal(t, getStatus, w.Code, w.Body.String())
	validateOpenAPIResponse(t, rechargeCodeListContract(t), rechargeCodesContractPath, "get", getStatus, w.Body.Bytes())

	request = httptest.NewRequest(http.MethodPost, rechargeCodesContractPath, strings.NewReader(`{"amount_cents":25,"count":1}`))
	request.Header.Set("Authorization", "Bearer "+bearer)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", key)
	w = httptest.NewRecorder()
	f.router.ServeHTTP(w, request)
	require.Equal(t, postStatus, w.Code, w.Body.String())
	validateOpenAPIResponse(t, rechargeCodeListContract(t), rechargeCodesContractPath, "post", postStatus, w.Body.Bytes())
	t.Logf("#1-4 %s: menu=%t GET=%d POST=%d", key, menuVisible, getStatus, postStatus)
}

func menuTreeHasPath(nodes []identity.MenuNode, path string) bool {
	for _, node := range nodes {
		if node.Path != nil && *node.Path == path {
			return true
		}
		if menuTreeHasPath(node.Children, path) {
			return true
		}
	}
	return false
}
