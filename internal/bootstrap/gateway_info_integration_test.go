package bootstrap

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/omwk/go-admin-api/internal/kernel/config"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
)

const gatewayInfoContractPath = "/api/v1/admin/gateway/info"
const portalMetaContractPath = "/api/v1/portal/meta"

func TestGatewayInfoIntegrationReadOnlyPermissionAndContract(t *testing.T) {
	// BE-IDN-032 §4: read access requires gateway:client:list and returns deployment settings.
	f := newAdminFixture(t)
	profiles, err := identity.NewProfileService(newProfileStore(f.database))
	require.NoError(t, err)
	cfg := &config.Config{
		Tenant: config.Tenant{PlatformID: 1},
		Crypto: config.Crypto{MasterKey: base64.StdEncoding.EncodeToString(shopRandomBytes(t, 32)), KeyVersion: 1},
		Gateway: config.Gateway{
			PublicBaseURL:  "https://api.example:8443",
			AllowedOrigins: []string{"https://admin.example", "http://localhost:3000"},
		},
	}
	require.NoError(t, registerGatewayRoutes(f.router, f.identityFixture.service, profiles, f.database, cfg))
	doc := observationContract(t)
	tokens := f.login(t)
	for _, tc := range []struct {
		bearer string
		status int
	}{{"", 401}, {tokens.AccessToken, 403}} {
		w := gatewayInfoRequest(f.router, http.MethodGet, tc.bearer)
		require.Equal(t, tc.status, w.Code, w.Body.String())
		validateOpenAPIResponse(t, doc, gatewayInfoContractPath, "get", w.Code, w.Body.Bytes())
	}
	portalBaseURL := assertPortalMetaAccess(t, f, tokens.AccessToken, cfg.Gateway.PublicBaseURL)

	grantGatewayInfoPermission(t, f)
	w := gatewayInfoRequest(f.router, http.MethodGet, tokens.AccessToken)
	require.Equal(t, 200, w.Code, w.Body.String())
	validateOpenAPIResponse(t, doc, gatewayInfoContractPath, "get", w.Code, w.Body.Bytes())
	require.Contains(t, w.Body.String(), `"data":{"public_base_url":"https://api.example:8443","allowed_origins":["https://admin.example","http://localhost:3000"]}`)
	var adminInfo struct {
		Data struct {
			PublicBaseURL string `json:"public_base_url"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &adminInfo))
	require.Equal(t, cfg.Gateway.PublicBaseURL, adminInfo.Data.PublicBaseURL)
	require.Equal(t, adminInfo.Data.PublicBaseURL, portalBaseURL)
	t.Logf("#2 Portal and admin public_base_url match the configured value %q", adminInfo.Data.PublicBaseURL)
	post := gatewayInfoRequest(f.router, http.MethodPost, tokens.AccessToken)
	require.Equal(t, 405, post.Code, post.Body.String())

	router := identityRouter(t, f.identityFixture)
	cfg.Gateway.AllowedOrigins = nil
	require.NoError(t, registerGatewayRoutes(router, f.identityFixture.service, profiles, f.database, cfg))
	w = gatewayInfoRequest(router, http.MethodGet, tokens.AccessToken)
	require.Equal(t, 200, w.Code, w.Body.String())
	validateOpenAPIResponse(t, doc, gatewayInfoContractPath, "get", w.Code, w.Body.Bytes())
	require.Contains(t, w.Body.String(), `"allowed_origins":[]`)
}

func assertPortalMetaAccess(t *testing.T, f *adminFixture, bearer, publicBaseURL string) string {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var roleCount int64
	require.NoError(t, q.Model(&model.UserRole{}).Where("tenant_id = ? AND user_id = ?", f.user.TenantID, f.user.ID).Count(&roleCount).Error)
	require.Zero(t, roleCount)

	doc := readPortalContract(t)
	req := httptest.NewRequest(http.MethodGet, portalMetaContractPath, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	validateOpenAPIResponse(t, doc, portalMetaContractPath, "get", w.Code, w.Body.Bytes())
	var meta struct {
		Data map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	require.Equal(t, map[string]string{"public_base_url": publicBaseURL, "signature_version": "2"}, meta.Data)
	var accountCount int64
	require.NoError(t, q.Table("billing_account").Where("tenant_id = ? AND owner_user_id = ?", f.user.TenantID, f.user.ID).Count(&accountCount).Error)
	require.Zero(t, accountCount)
	t.Logf("#1 user with %d roles: HTTP %d, data=%v, billing accounts=%d", roleCount, w.Code, meta.Data, accountCount)

	anonymous := httptest.NewRecorder()
	f.router.ServeHTTP(anonymous, httptest.NewRequest(http.MethodGet, portalMetaContractPath, nil))
	require.Equal(t, http.StatusUnauthorized, anonymous.Code, anonymous.Body.String())
	validateOpenAPIResponse(t, doc, portalMetaContractPath, "get", anonymous.Code, anonymous.Body.Bytes())
	t.Logf("#3 anonymous: HTTP %d", anonymous.Code)
	return meta.Data["public_base_url"]
}

func gatewayInfoRequest(router http.Handler, method, bearer string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, gatewayInfoContractPath, nil)
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func grantGatewayInfoPermission(t *testing.T, f *adminFixture) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	tenant := f.user.TenantID
	role := model.Role{TenantID: tenant, Code: "gateway-info-reader", Name: "Gateway Info Reader", DataScope: "self", Status: "active"}
	require.NoError(t, q.Create(&role).Error)
	var point model.Permission
	require.NoError(t, q.Select("id").Where("tenant_id = ? AND code = ?", tenant, permission.GatewayClientList).Take(&point).Error)
	require.NoError(t, q.Create(&model.RolePermission{TenantID: tenant, RoleID: role.ID, PermissionID: point.ID}).Error)
	require.NoError(t, q.Create(&model.UserRole{TenantID: tenant, RoleID: role.ID, UserID: f.user.ID}).Error)
}
