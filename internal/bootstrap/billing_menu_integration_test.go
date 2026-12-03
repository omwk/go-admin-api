package bootstrap

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
)

func TestSeedBillingMenusIntegrationVisibilityAndPermissions(t *testing.T) {
	f := newAdminFixture(t)
	const menusURL = "/api/v1/auth/menus"
	const rootPath = "/billing"
	pages := []struct{ path, name, component, code string }{
		{"/billing/wallets", "钱包", "billing/wallets/index", permission.BillingWalletList},
		{"/billing/codes", "兑换码", "billing/codes/index", permission.BillingWalletRecharge},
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
	doc := rechargeCodeListContract(t)
	tenant := nav.User.TenantID
	rows := seedMenuRows(t, f.identityFixture, tenant)
	role := createAdminRole(t, f, "billing-menu-reader")
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	for _, path := range []string{rootPath, pages[0].path, pages[1].path} {
		require.NoError(t, q.Create(&model.RoleMenu{TenantID: tenant, RoleID: role.ID, MenuID: rows[path].ID}).Error)
	}
	require.NoError(t, q.Create(&model.UserRole{TenantID: tenant, RoleID: role.ID, UserID: f.user.ID}).Error)
	for i, page := range pages {
		var p model.Permission
		require.NoError(t, q.Where("tenant_id = ? AND code = ?", tenant, page.code).Take(&p).Error)
		grant := model.RolePermission{TenantID: tenant, RoleID: role.ID, PermissionID: p.ID}
		require.NoError(t, q.Create(&grant).Error)
		bearer := f.login(t).AccessToken
		w, nav = profileRequest(t, f.router, menusURL, bearer)
		require.Equal(t, 200, w.Code)
		require.Contains(t, nav.Permissions, page.code)
		require.NotContains(t, nav.Permissions, pages[1-i].code)
		root, found = s1bNavigationNode(nav.Menus, rootPath)
		require.True(t, found)
		require.Len(t, root.Children, 1)
		require.Equal(t, page.path, *root.Children[0].Path)
		request := httptest.NewRequest(http.MethodGet, rechargeCodesContractPath, nil)
		request.Header.Set("Authorization", "Bearer "+bearer)
		w = httptest.NewRecorder()
		f.router.ServeHTTP(w, request)
		want := http.StatusForbidden
		if page.code == permission.BillingWalletRecharge {
			want = http.StatusOK
		}
		require.Equal(t, want, w.Code)
		validateOpenAPIResponse(t, doc, rechargeCodesContractPath, "get", want, w.Body.Bytes())
		require.NoError(t, q.Delete(&grant).Error)
		t.Logf("#2 without %s: only %s; GET recharge codes=%d", pages[1-i].code, page.path, w.Code)
	}
}
