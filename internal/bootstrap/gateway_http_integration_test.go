package bootstrap

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/stretchr/testify/require"
)

func TestGatewayHTTPIntegrationPublicContractAndMarkers(t *testing.T) {
	// REQ-GW-001/003/006: a real normalized order produces only the reviewed DTO.
	f := newGatewayHTTPFixture(t)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	marker := f.randomValue(t)
	require.NoError(t, q.Table("sales_order").Where("id=?", f.orderID).Updates(map[string]any{"external_order_id": marker, "platform_status": marker, "total_amount_cents": 987654321}).Error)
	require.NoError(t, q.Table("order_item").Where("order_id=?", f.orderID).Update("title", marker).Error)
	w, body := f.serve(t, f.sign(t, f.publicPath(), f.key.Secret))
	require.Equal(t, 200, w.Code, w.Body.String())
	var data map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body["data"], &data))
	require.ElementsMatch(t, []string{"id", "order_no", "status", "updated_at"}, mapKeys(data))
	require.JSONEq(t, fmt.Sprintf(`"%s"`, f.grant.PublicID), string(data["id"]))
	for _, forbidden := range []string{marker, "tenant_id", "shop_id", "platform_id", "external_order_id", "owner_user_id", "raw_id", "receiver", "cost_cents", "987654321"} {
		require.NotContains(t, w.Body.String(), forbidden)
	}
	require.Contains(t, w.Header().Get("Cache-Control"), "no-store")
	f.noLeaks(t, "application logs", f.logs.text())
	f.noLeaks(t, "SQL logs", f.sqlLogs.text())
	w, _ = f.serve(t, f.sign(t, "/open/v1/admin/users", f.key.Secret))
	require.Equal(t, 404, w.Code)
	w, _ = f.manage(t, "GET", "/orders", nil, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	var calls int64
	require.NoError(t, q.Table("api_call_log").Count(&calls).Error)
	require.EqualValues(t, 1, calls)
	var units int64
	require.NoError(t, q.Table("api_call_meter").Select("coalesce(sum(units),0)").Scan(&units).Error)
	require.EqualValues(t, 1, units)
}

func TestGatewayProxyIntegrationUpstreamAndSanitizedLogs(t *testing.T) {
	f := newGatewayHTTPFixture(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/proxy/item-17", r.URL.Path)
		if r.URL.Query().Get("value") == "fail" {
			w.WriteHeader(http.StatusInternalServerError)
			_, writeErr := w.Write([]byte(`{"error":"private-upstream-body"}`))
			require.NoError(t, writeErr)
			return
		}
		_, writeErr := w.Write([]byte(`{"value":"upstream-ok"}`))
		require.NoError(t, writeErr)
	}))
	defer upstream.Close()
	service, err := integration.NewService(&integrationStore{database: f.database}, nil, true, time.Now)
	require.NoError(t, err)
	actor := integration.Actor{TenantID: 1, UserID: f.gatewayActor().UserID}
	definition, err := service.Create(f.ctx, actor, integration.Input{Name: "proxy fixture", BaseURL: upstream.URL, AuthType: "none", TimeoutMS: 5000, Status: "active"})
	require.NoError(t, err)
	endpoint, err := service.SaveEndpoint(f.ctx, actor, definition.ID, 0, integration.EndpointInput{
		Code: "proxy-endpoint", Name: "Proxy endpoint", Method: http.MethodGet, Path: "/proxy/{id}", Status: "active",
		Parameters: []integration.Parameter{{Name: "id", In: "path", Required: true, Type: "string"}, {Name: "value", In: "query", Required: true, Type: "string"}},
	})
	require.NoError(t, err)
	integrationID, endpointID := definition.ID, endpoint.ID
	created, response := f.manage(t, http.MethodPost, "/api-routes", map[string]any{
		"name": "Proxy fixture", "code": "proxy.fixture", "capability": "proxy.fixture", "route_type": "proxy",
		"integration_id": integrationID, "endpoint_id": endpointID, "method": http.MethodGet,
		"path": "/open/v1/proxy/:id", "route_group": "proxy", "visibility": "public", "status": "enabled", "billing_mode": "free", "units_per_call": 1,
	}, "")
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var createdRoute struct {
		Data gateway.Route `json:"data"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &createdRoute))
	route := createdRoute.Data
	require.NotZero(t, route.ID)
	require.Equal(t, "proxy", route.RouteType)
	require.JSONEq(t, "0", string(response["code"]))
	routes, err := f.gate.ListRoutes(f.ctx, f.gatewayActor())
	require.NoError(t, err)
	var listed gateway.Route
	for _, candidate := range routes {
		if candidate.ID == route.ID {
			listed = candidate
			break
		}
	}
	require.Equal(t, "proxy", listed.RouteType)
	require.NotNil(t, listed.IntegrationName)
	require.Equal(t, "proxy fixture", *listed.IntegrationName)
	require.NotNil(t, listed.EndpointCode)
	require.Equal(t, "proxy-endpoint", *listed.EndpointCode)

	changedType := route
	changedType.RouteType = "native"
	_, err = f.gate.SaveRoute(f.ctx, f.gatewayActor(), changedType)
	require.Equal(t, 400, errs.From(err).HTTPStatus)
	mismatchedMethod := route
	mismatchedMethod.ID, mismatchedMethod.Version = 0, 0
	mismatchedMethod.Code, mismatchedMethod.Capability = "proxy.method-mismatch", "proxy.method-mismatch"
	mismatchedMethod.Method, mismatchedMethod.Path = http.MethodPost, "/open/v1/proxy/method-mismatch"
	_, err = f.gate.SaveRoute(f.ctx, f.gatewayActor(), mismatchedMethod)
	require.Equal(t, "端点方法 GET 与路由方法 POST 不一致", err.Error())
	conflictingPath := route
	conflictingPath.ID, conflictingPath.Version = 0, 0
	conflictingPath.Code, conflictingPath.Capability = "proxy.path-conflict", "proxy.path-conflict"
	conflictingPath.Path = f.route.Path
	_, err = f.gate.SaveRoute(f.ctx, f.gatewayActor(), conflictingPath)
	require.Equal(t, 409, errs.From(err).HTTPStatus)
	require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), f.client.ID, route.ID, "active", nil, gateway.QuotaLimits{}))
	f.trialOpen.SetProxyExecutor(gatewayProxyExecutor{service: service})
	invalidRoute := map[string]any{
		"name": "Invalid proxy", "code": "proxy.invalid", "capability": "proxy.invalid", "route_type": "proxy",
		"integration_id": integrationID, "endpoint_id": endpointID, "method": http.MethodGet,
		"path": "/open/v1/proxy/invalid", "route_group": "proxy", "visibility": "public", "status": "enabled", "billing_mode": "metered", "units_per_call": 1,
	}
	invalidBilling, billingBody := f.manage(t, http.MethodPost, "/api-routes", invalidRoute, "")
	require.Equal(t, http.StatusBadRequest, invalidBilling.Code, invalidBilling.Body.String())
	require.JSONEq(t, `"计费方式必须是 free、per_call 或 package"`, string(billingBody["message"]))
	t.Logf("#6 invalid billing mode: HTTP %d message=%s", invalidBilling.Code, billingBody["message"])
	invalidRoute["billing_mode"] = "free"
	invalidRoute["visibility"] = "xxx"
	invalidVisibility, visibilityBody := f.manage(t, http.MethodPost, "/api-routes", invalidRoute, "")
	require.Equal(t, http.StatusBadRequest, invalidVisibility.Code, invalidVisibility.Body.String())
	require.JSONEq(t, `"可见性必须是 public 或 private"`, string(visibilityBody["message"]))
	t.Logf("#7 invalid visibility: HTTP %d message=%s", invalidVisibility.Code, visibilityBody["message"])
	invalidRoute["visibility"] = "public"
	invalidRoute["price_cents"] = -1
	invalidPrice, _ := f.manage(t, http.MethodPost, "/api-routes", invalidRoute, "")
	require.Equal(t, http.StatusBadRequest, invalidPrice.Code, invalidPrice.Body.String())
	invalidRoute["price_cents"] = 0
	invalidRoute["units_per_call"] = 0
	invalidUnits, _ := f.manage(t, http.MethodPost, "/api-routes", invalidRoute, "")
	require.Equal(t, http.StatusBadRequest, invalidUnits.Code, invalidUnits.Body.String())

	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var metersBefore int64
	require.NoError(t, q.Table("api_call_meter").Where("route_id=?", route.ID).Count(&metersBefore).Error)
	trial, _ := f.manage(t, http.MethodPost, fmt.Sprintf("/api-clients/%d/try", f.client.ID), gateway.TryInput{
		RouteID: route.ID, Path: "/open/v1/proxy/item-17", Query: map[string]string{"value": "trial-ok"},
	}, "")
	require.Equal(t, http.StatusOK, trial.Code, trial.Body.String())
	var trialEnvelope struct {
		Data gateway.TryResult `json:"data"`
	}
	require.NoError(t, json.Unmarshal(trial.Body.Bytes(), &trialEnvelope))
	require.Equal(t, http.StatusOK, trialEnvelope.Data.StatusCode)
	require.Equal(t, map[string]any{"value": "upstream-ok"}, trialEnvelope.Data.Response)
	require.False(t, trialEnvelope.Data.Billing.Billed)
	t.Logf("#1 proxy trial: status_code=%d response=%v", trialEnvelope.Data.StatusCode, trialEnvelope.Data.Response)
	missingParam, missingBody := f.manage(t, http.MethodPost, fmt.Sprintf("/api-clients/%d/try", f.client.ID), gateway.TryInput{
		RouteID: route.ID, Path: "/open/v1/proxy/item-17",
	}, "")
	require.Equal(t, http.StatusOK, missingParam.Code, missingParam.Body.String())
	var missingResult gateway.TryResult
	require.NoError(t, json.Unmarshal(missingBody["data"], &missingResult))
	require.Equal(t, http.StatusBadRequest, missingResult.StatusCode)
	require.Equal(t, 10001, missingResult.ErrorCode)
	require.Equal(t, "必填参数 value 缺失", missingResult.Response.(map[string]any)["message"])
	t.Logf("#2 missing proxy parameter: status_code=%d response=%v", missingResult.StatusCode, missingResult.Response)
	require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), f.client.ID, route.ID, "suspended", nil, gateway.QuotaLimits{}))
	unauthorized, unauthorizedBody := f.manage(t, http.MethodPost, fmt.Sprintf("/api-clients/%d/try", f.client.ID), gateway.TryInput{
		RouteID: route.ID, Path: "/open/v1/proxy/item-17", Query: map[string]string{"value": "trial-ok"},
	}, "")
	require.Equal(t, http.StatusOK, unauthorized.Code, unauthorized.Body.String())
	var unauthorizedResult gateway.TryResult
	require.NoError(t, json.Unmarshal(unauthorizedBody["data"], &unauthorizedResult))
	require.Equal(t, http.StatusForbidden, unauthorizedResult.StatusCode)
	t.Logf("#4 suspended proxy grant: status_code=%d", unauthorizedResult.StatusCode)
	require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), f.client.ID, route.ID, "active", nil, gateway.QuotaLimits{}))
	var metersAfter int64
	require.NoError(t, q.Table("api_call_meter").Where("route_id=?", route.ID).Count(&metersAfter).Error)
	require.Equal(t, metersBefore, metersAfter)
	t.Logf("#5 proxy trials: meter rows before=%d after=%d", metersBefore, metersAfter)

	w, body := f.serve(t, f.sign(t, "/open/v1/proxy/item-17?unknown=query-marker", f.key.Secret))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.JSONEq(t, `"参数 unknown 未在端点中声明"`, string(body["message"]))
	w, body = f.serve(t, f.sign(t, "/open/v1/proxy/item-17", f.key.Secret))
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.JSONEq(t, `"必填参数 value 缺失"`, string(body["message"]))

	w, _ = f.serve(t, f.sign(t, "/open/v1/proxy/item-17?value=ok", f.key.Secret))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var successEnvelope map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &successEnvelope))
	require.EqualValues(t, 0, successEnvelope["code"])
	require.Equal(t, map[string]any{"value": "upstream-ok"}, successEnvelope["data"])
	var meteredCalls int64
	require.NoError(t, q.Table("api_call_meter").Where("route_id=?", route.ID).Count(&meteredCalls).Error)
	require.EqualValues(t, 1, meteredCalls)
	w, _ = f.serve(t, f.sign(t, "/open/v1/proxy/item-17?value=fail", f.key.Secret))
	require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
	require.EqualValues(t, 80201, envelope["code"])
	require.Equal(t, map[string]any{"upstream_status": float64(http.StatusInternalServerError)}, envelope["data"])
	require.NotContains(t, w.Body.String(), "private-upstream-body")
	require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), f.client.ID, route.ID, "suspended", nil, gateway.QuotaLimits{}))
	w, _ = f.serve(t, f.sign(t, "/open/v1/proxy/item-17?value=ok", f.key.Secret))
	require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
	require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), f.client.ID, route.ID, "active", nil, gateway.QuotaLimits{}))

	var gatewayPath string
	require.NoError(t, q.Table("api_call_log").Select("path").Where("route_id=?", route.ID).Order("called_at DESC").Limit(1).Scan(&gatewayPath).Error)
	require.Equal(t, "/open/v1/proxy/:id", gatewayPath)
	var unsafeLogValues int64
	require.NoError(t, q.Table("integration_call_log").Where("tenant_id=? AND (caller <> 'gateway' OR trace_id IS NULL)", 1).Count(&unsafeLogValues).Error)
	require.Zero(t, unsafeLogValues)
	require.NoError(t, q.Table("integration_call_log").Where("tenant_id=? AND (COALESCE(error_code,'') LIKE '%query-marker%' OR COALESCE(trace_id,'') LIKE '%query-marker%')", 1).Count(&unsafeLogValues).Error)
	require.Zero(t, unsafeLogValues)
	require.NotContains(t, f.logs.text(), "private-upstream-body")
	require.NotContains(t, f.logs.text(), "query-marker")
}

func TestGatewayHTTPIntegrationDoubleGateAndAuthorization(t *testing.T) {
	f := newGatewayHTTPFixture(t)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	for _, change := range []map[string]any{{"status": "disabled"}, {"visibility": "private"}, {"capability": "admin.secret"}, {"billing_mode": "per_call"}} {
		require.NoError(t, q.Table("api_route").Where("id=?", f.route.ID).Updates(change).Error)
		w, body := f.serve(t, f.sign(t, f.publicPath(), f.key.Secret))
		require.Equal(t, 404, w.Code, w.Body.String())
		require.Equal(t, "80201", string(body["code"]))
		require.JSONEq(t, `"接口不可用"`, string(body["message"]))
		require.NoError(t, q.Table("api_route").Where("id=?", f.route.ID).Updates(map[string]any{"status": "enabled", "visibility": "public", "capability": "order.status", "billing_mode": "free"}).Error)
	}
	require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), f.client.ID, f.route.ID, "suspended", nil, gateway.QuotaLimits{}))
	w, body := f.serve(t, f.sign(t, f.publicPath(), f.key.Secret))
	require.Equal(t, 403, w.Code)
	require.Equal(t, "80104", string(body["code"]))
	require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), f.client.ID, f.route.ID, "active", nil, gateway.QuotaLimits{}))
	require.NoError(t, f.resources.Revoke(f.ctx, f.gatewayActor(), f.client.ID, f.grant.ID, f.grant.Version))
	w, body = f.serve(t, f.sign(t, f.publicPath(), f.key.Secret))
	require.Equal(t, 404, w.Code)
	require.Equal(t, "10003", string(body["code"]))
	w, body = f.serve(t, f.sign(t, "/open/v1/orders/"+ulid.Make().String()+"/status", f.key.Secret))
	require.Equal(t, 404, w.Code)
	require.Equal(t, "10003", string(body["code"]))
}

func TestGatewayHTTPIntegrationUniformAuthenticationAndRevocation(t *testing.T) {
	f := newGatewayHTTPFixture(t)
	bad := f.sign(t, f.publicPath(), f.randomValue(t))
	expired := f.sign(t, f.publicPath(), f.key.Secret)
	expired.Header.Set("X-Timestamp", fmt.Sprint(f.now.Unix()-301))
	replay := f.sign(t, f.publicPath(), f.key.Secret)
	w, _ := f.serve(t, replay)
	require.Equal(t, 200, w.Code)
	for _, r := range []*http.Request{bad, expired, replay} {
		w, body := f.serve(t, r)
		require.Equal(t, 401, w.Code, w.Body.String())
		require.JSONEq(t, `"应用凭证不可用"`, string(body["message"]))
	}
	require.NoError(t, f.life.Revoke(f.ctx, f.gatewayActor(), f.client.ID, f.key.ID))
	w, body := f.serve(t, f.sign(t, f.publicPath(), f.key.Secret))
	require.Equal(t, 401, w.Code)
	require.Equal(t, "80102", string(body["code"]))
	require.JSONEq(t, `"应用凭证不可用"`, string(body["message"]))
}

func TestGatewayHTTPIntegrationResourceCeilingAndLiveOwnerScope(t *testing.T) {
	for _, name := range []string{"other application", "other tenant", "expired grant", "owner permission removed", "shop transferred", "resource removed"} {
		t.Run(name, func(t *testing.T) {
			f := newGatewayHTTPFixture(t)
			q, cancel := f.database.WithContext(f.ctx)
			defer cancel()
			switch name {
			case "other application":
				var err error
				f.client, f.key, err = f.life.Create(f.ctx, f.gatewayActor(), "different-app", f.gatewayActor().UserID, nil)
				require.NoError(t, err)
				require.NoError(t, f.gate.GrantRoute(f.ctx, f.gatewayActor(), f.client.ID, f.route.ID, "active", nil, gateway.QuotaLimits{}))
			case "other tenant":
				require.NoError(t, q.Table("sales_order").Where("id=?", f.orderID).Update("tenant_id", 2).Error)
			case "expired grant":
				require.NoError(t, q.Table("api_client_resource_grant").Where("id=?", f.grant.ID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			case "owner permission removed":
				require.NoError(t, q.Table("sys_user").Where("id=?", f.gatewayActor().UserID).Update("is_super", false).Error)
				require.NoError(t, q.Table("sys_role_permission").Where("role_id IN (SELECT id FROM sys_role WHERE code=?)", identity.SuperAdminRoleCode).Delete(map[string]any{}).Error)
			case "shop transferred":
				ordinaryScopeActor(t, f.identityFixture, f.gatewayActor().UserID)
				require.NoError(t, q.Table("sys_role").Where("code=?", identity.SuperAdminRoleCode).Update("data_scope", "self").Error)
				require.NoError(t, q.Table("shop").Where("id=?", f.shop.ID).Update("owner_user_id", f.user.ID).Error)
			case "resource removed":
				require.NoError(t, q.Table("sales_order").Where("id=?", f.orderID).Update("deleted_at", time.Now()).Error)
			}
			w, body := f.serve(t, f.sign(t, f.publicPath(), f.key.Secret))
			require.Equal(t, 404, w.Code, w.Body.String())
			require.Equal(t, "10003", string(body["code"]))
			require.NotContains(t, body, "data")
		})
	}
}

func TestGatewayHTTPIntegrationManagementAndSecretReceipts(t *testing.T) {
	f := newGatewayHTTPFixture(t)
	assertGatewayCreateReceipt(t, f)
	path := fmt.Sprintf("/api-clients/%d/secrets", f.client.ID)
	key := f.randomValue(t)
	w, body := f.manage(t, "POST", path, map[string]any{"overlap_seconds": 3600}, key)
	require.Equal(t, 201, w.Code, w.Body.String())
	require.Contains(t, w.Header().Get("Cache-Control"), "no-store")
	var issued gateway.IssuedSecret
	require.NoError(t, json.Unmarshal(body["data"], &issued))
	require.NotEmpty(t, issued.Secret)
	f.markers = append(f.markers, issued.Secret, f.key.Secret)
	w, body = f.manage(t, "POST", path, map[string]any{"overlap_seconds": 3600}, key)
	require.Equal(t, 201, w.Code, w.Body.String())
	require.JSONEq(t, `{"delivered":true}`, string(body["data"]))
	w, _ = f.manage(t, "GET", path, nil, "")
	require.Equal(t, 200, w.Code)
	f.noLeaks(t, "secret list", w.Body.String())
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var receipts []string
	require.NoError(t, q.Table("idempotency_key").Select("response_body").Pluck("response_body", &receipts).Error)
	for _, value := range receipts {
		f.noLeaks(t, "idempotency receipts", value)
	}
	w, _ = f.manage(t, "DELETE", path+"/"+fmt.Sprint(issued.ID), nil, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	w, _ = f.serve(t, f.sign(t, f.publicPath(), issued.Secret))
	require.Equal(t, 401, w.Code)
	request := f.sign(t, "/api/v1/admin/api-clients", f.key.Secret)
	w, _ = f.serve(t, request)
	require.Equal(t, 401, w.Code)
	t.Log("#8 create and rotate return plaintext on the initial 201, then only delivered=true on replay")
}

func assertGatewayCreateReceipt(t *testing.T, f *gatewayHTTPFixture) {
	t.Helper()
	key := f.randomValue(t)
	input := map[string]any{"name": "create-receipt"}
	w, body := f.manage(t, "POST", "/api-clients", input, key)
	require.Equal(t, 201, w.Code)
	var created struct {
		Key gateway.IssuedSecret `json:"key"`
	}
	require.NoError(t, json.Unmarshal(body["data"], &created))
	require.True(t, created.Key.Secret != "", "creation must return the issued key")
	f.markers = append(f.markers, created.Key.Secret)
	w, body = f.manage(t, "POST", "/api-clients", input, key)
	require.Equal(t, 201, w.Code)
	f.noLeaks(t, "creation replay", w.Body.String())
	require.JSONEq(t, `{"delivered":true}`, string(body["data"]))
}
