package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
	"github.com/omwk/go-admin-api/internal/modules/portal"
	"github.com/stretchr/testify/require"
)

const (
	portalRoutesPath = "/api/v1/portal/routes"
	portalKeyRoutes  = "/api/v1/portal/keys/{id}/routes"
	portalKeyGrant   = portalKeyRoutes + "/{grant_id}"
)

func TestGatewayPortalSubscribeIntegrationLifecycle(t *testing.T) {
	f := newGatewayHTTPFixture(t)
	registerPortalSubscriptionFixture(t, f)
	privateID, disabledID, foreignID := assertPortalSubscribableRoutes(t, f)
	created, body := portalRequest(t, f, http.MethodPost, "/api/v1/portal/keys", map[string]any{"name": "subscription-key"})
	require.Equal(t, 201, created.Code)
	var key portalIssued
	require.NoError(t, json.Unmarshal(body["data"], &key))
	path := fmt.Sprintf("/api/v1/portal/keys/%d/routes", key.Client.ID)
	listed, empty := portalRequest(t, f, http.MethodGet, path, nil)
	require.Equal(t, 200, listed.Code)
	require.JSONEq(t, `[]`, string(empty["data"]))
	grantID := assertPortalSubscriptionCreated(t, f, path, key.Client.ID)
	orderGrant, err := f.resources.Grant(f.ctx, f.gatewayActor(), key.Client.ID, f.orderID)
	require.NoError(t, err)
	server := httptest.NewServer(f.handler)
	t.Cleanup(server.Close)
	assertPortalSignedStatus(t, f, server, key, orderGrant.PublicID, 200, 0, 3)
	assertPortalSubscriptionRejections(t, f, path, grantID, privateID, disabledID, foreignID)
	assertPortalExistingGrantScope(t, f, path, key.Client.ID, privateID, grantID)
	revokePath := fmt.Sprintf("%s/%d", path, grantID)
	revoked, _ := portalRequest(t, f, http.MethodDelete, revokePath, nil, "remove-subscription")
	require.Equal(t, 204, revoked.Code)
	validateOpenAPIResponse(t, readPortalContract(t), portalKeyGrant, "delete", revoked.Code, revoked.Body.Bytes())
	replay, _ := portalRequest(t, f, http.MethodDelete, revokePath, nil, "remove-subscription")
	require.Equal(t, 204, replay.Code)
	mismatch, _ := portalRequest(t, f, http.MethodDelete, fmt.Sprintf("%s/%d", path, grantID+1), nil, "remove-subscription")
	require.Equal(t, 409, mismatch.Code)
	listed, empty = portalRequest(t, f, http.MethodGet, path, nil)
	require.Equal(t, 200, listed.Code)
	require.JSONEq(t, `[]`, string(empty["data"]))
	t.Logf("#5 DELETE %s -> HTTP %d", revokePath, revoked.Code)
	assertPortalSignedStatus(t, f, server, key, orderGrant.PublicID, 403, 80104, 5)
	assertPortalSubscriptionAudit(t, f, key.Client.ID)
}

func registerPortalSubscriptionFixture(t *testing.T, f *gatewayHTTPFixture) {
	t.Helper()
	money, err := billing.NewService(&billingStore{database: f.database}, func() time.Time { return f.now })
	require.NoError(t, err)
	observations, err := gateway.NewObservationService(f.gate, func() time.Time { return f.now }, 1, func(context.Context) (*gateway.OpenHandler, func() error, error) {
		return f.trialOpen, func() error { return nil }, nil
	})
	require.NoError(t, err)
	service, err := portal.NewService(&portalStore{database: f.database}, money, f.life, f.gate, observations)
	require.NoError(t, err)
	require.NoError(t, portal.RegisterRoutes(f.router, f.identityFixture.service, service, newIdempotencyStore(f.database), ""))
}

func assertPortalSubscribableRoutes(t *testing.T, f *gatewayHTTPFixture) (int64, int64, int64) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	foreignTenant, _, _ := createForeignGatewayGrant(t, f)
	var ids []int64
	for _, tc := range []struct {
		tenant                   int64
		code, visibility, status string
	}{
		{f.gatewayActor().TenantID, "private", "private", "enabled"},
		{f.gatewayActor().TenantID, "disabled", "public", "disabled"},
		{foreignTenant, "foreign", "public", "enabled"},
	} {
		var id int64
		require.NoError(t, q.Raw(`INSERT INTO api_route
			(tenant_id,code,name,capability,method,path,route_group,visibility,status,billing_mode,created_by)
			VALUES (?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, tc.tenant, tc.code, tc.code, f.route.Capability, "GET", "/open/v1/"+tc.code,
			f.route.RouteGroup, tc.visibility, tc.status, "free", f.gatewayActor().UserID).Scan(&id).Error)
		require.Positive(t, id)
		ids = append(ids, id)
	}
	w, body := portalRequest(t, f, http.MethodGet, portalRoutesPath, nil)
	require.Equal(t, 200, w.Code)
	validateOpenAPIResponse(t, readPortalContract(t), portalRoutesPath, "get", w.Code, w.Body.Bytes())
	var routes []struct{ ID int64 }
	require.NoError(t, json.Unmarshal(body["data"], &routes))
	require.Len(t, routes, 1)
	require.Equal(t, f.route.ID, routes[0].ID)
	t.Logf("#1 GET %s -> HTTP %d, route IDs=[%d] (private, disabled, other tenant absent)", portalRoutesPath, w.Code, routes[0].ID)
	return ids[0], ids[1], ids[2]
}

func assertPortalSubscriptionCreated(t *testing.T, f *gatewayHTTPFixture, path string, clientID int64) int64 {
	t.Helper()
	payload := map[string]any{"route_id": f.route.ID}
	w, body := portalRequest(t, f, http.MethodPost, path, payload, "add-subscription")
	require.Equal(t, 201, w.Code, w.Body.String())
	doc := readPortalContract(t)
	validateOpenAPIResponse(t, doc, portalKeyRoutes, "post", w.Code, w.Body.Bytes())
	var saved struct {
		ID           int64  `json:"grant_id"`
		RouteID      int64  `json:"route_id"`
		QuotaDaily   int64  `json:"quota_daily"`
		QuotaMonthly int64  `json:"quota_monthly"`
		Status       string `json:"status"`
	}
	require.NoError(t, json.Unmarshal(body["data"], &saved))
	require.Positive(t, saved.ID)
	require.Equal(t, f.route.ID, saved.RouteID)
	require.Equal(t, "active", saved.Status)
	require.Zero(t, saved.QuotaDaily)
	require.Zero(t, saved.QuotaMonthly)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var count int64
	require.NoError(t, q.Table("api_client_route").Where("tenant_id=? AND client_id=? AND id=? AND route_id=? AND status='active' AND quota_daily=0 AND quota_monthly=0 AND expires_at IS NULL",
		f.gatewayActor().TenantID, clientID, saved.ID, f.route.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	replay, replayBody := portalRequest(t, f, http.MethodPost, path, payload, "add-subscription")
	require.Equal(t, 201, replay.Code)
	require.JSONEq(t, string(body["data"]), string(replayBody["data"]))
	listed, items := portalRequest(t, f, http.MethodGet, path, nil)
	require.Equal(t, 200, listed.Code)
	validateOpenAPIResponse(t, doc, portalKeyRoutes, "get", listed.Code, listed.Body.Bytes())
	require.JSONEq(t, "["+string(body["data"])+"]", string(items["data"]))
	t.Logf("#2 POST %s -> HTTP %d, api_client_route rows=%d (active, daily/monthly=0)", path, w.Code, count)
	return saved.ID
}

func assertPortalSubscriptionRejections(t *testing.T, f *gatewayHTTPFixture, path string, grantID, privateID, disabledID, foreignID int64) {
	t.Helper()
	doc := readPortalContract(t)
	for _, tc := range []struct {
		name    string
		payload map[string]any
		status  int
	}{
		{"#4 duplicate", map[string]any{"route_id": f.route.ID}, 409},
		{"#7 non-public", map[string]any{"route_id": privateID}, 404},
		{"disabled", map[string]any{"route_id": disabledID}, 404},
		{"other tenant", map[string]any{"route_id": foreignID}, 404},
		{"invalid route_id", map[string]any{"route_id": 0}, 400},
		{"quota field", map[string]any{"route_id": f.route.ID, "quota_daily": 1}, 400},
	} {
		w, _ := portalRequest(t, f, http.MethodPost, path, tc.payload)
		require.Equal(t, tc.status, w.Code, tc.name)
		validateOpenAPIResponse(t, doc, portalKeyRoutes, "post", w.Code, w.Body.Bytes())
		t.Logf("%s -> HTTP %d", tc.name, w.Code)
	}
	peer := createObservationUser(t, f, f.gatewayActor().TenantID, "portal-subscribe-peer", false, f.user.DepartmentID)
	ownerBearer := f.bearer
	defer func() { f.bearer = ownerBearer }()
	f.bearer = observationLogin(t, f, peer.TenantID, peer.Username)
	for _, tc := range []struct {
		method, path, contract string
		payload                any
	}{
		{http.MethodGet, path, portalKeyRoutes, nil},
		{http.MethodPost, path, portalKeyRoutes, map[string]any{"route_id": f.route.ID}},
		{http.MethodDelete, fmt.Sprintf("%s/%d", path, grantID), portalKeyGrant, nil},
	} {
		w, _ := portalRequest(t, f, tc.method, tc.path, tc.payload)
		require.Equal(t, 404, w.Code)
		validateOpenAPIResponse(t, doc, tc.contract, strings.ToLower(tc.method), w.Code, w.Body.Bytes())
		t.Logf("#6 peer %s %s -> HTTP %d", tc.method, tc.path, w.Code)
	}
}

func assertPortalExistingGrantScope(t *testing.T, f *gatewayHTTPFixture, path string, clientID, privateID, grantID int64) {
	t.Helper()
	// Existing management grants can include private routes and other keys.
	require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), clientID, privateID, "active", nil, gateway.QuotaLimits{}))
	listed, body := portalRequest(t, f, http.MethodGet, path, nil)
	require.Equal(t, 200, listed.Code)
	var routes []struct {
		ID int64 `json:"grant_id"`
	}
	require.NoError(t, json.Unmarshal(body["data"], &routes))
	require.Len(t, routes, 1)
	require.Equal(t, grantID, routes[0].ID)
	otherGrantID := gatewayRouteGrantID(t, f, f.route.ID)
	w, _ := portalRequest(t, f, http.MethodDelete, fmt.Sprintf("%s/%d", path, otherGrantID), nil)
	require.Equal(t, 404, w.Code)
}

func assertPortalSignedStatus(t *testing.T, f *gatewayHTTPFixture, server *httptest.Server, key portalIssued, orderID string, status, code, criterion int) {
	t.Helper()
	signer := *f
	signer.client.AppID = key.Client.AppID
	signed := signer.sign(t, "/open/v1/orders/"+orderID+"/status", key.Key.Secret)
	request, err := http.NewRequestWithContext(f.ctx, signed.Method, server.URL+signed.URL.RequestURI(), nil)
	require.NoError(t, err)
	request.Header = signed.Header
	response, err := server.Client().Do(request)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	require.NoError(t, response.Body.Close())
	require.NoError(t, err)
	var envelope struct{ Code int }
	require.NoError(t, json.Unmarshal(body, &envelope))
	require.Equal(t, status, response.StatusCode, string(body))
	require.Equal(t, code, envelope.Code)
	t.Logf("#%d HMAC GET %s -> HTTP %d, code=%d", criterion, request.URL.Path, response.StatusCode, envelope.Code)
}

func assertPortalSubscriptionAudit(t *testing.T, f *gatewayHTTPFixture, clientID int64) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var actions []string
	require.NoError(t, q.Table("audit_log").Where("tenant_id=? AND actor_id=? AND resource_type='api_client_route' AND resource_id=? AND result='success'",
		f.gatewayActor().TenantID, f.gatewayActor().UserID, fmt.Sprintf("%d:%d", clientID, f.route.ID)).Order("id").Pluck("action", &actions).Error)
	require.Equal(t, []string{"gateway.route.grant", "gateway.route.revoke"}, actions)
	t.Logf("#8 audit actions=%v", actions)
}
