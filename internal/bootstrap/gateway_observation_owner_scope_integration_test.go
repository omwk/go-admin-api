package bootstrap

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/modules/gateway"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
)

func TestGatewayObservabilityIntegrationOwnerScope(t *testing.T) {
	// BE-IDN-053: scope follows client ownership for ordinary users and the tenant boundary for supers.
	f := newGatewayHTTPFixture(t)
	platformBearer := f.bearer
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()

	role := createObservationReadRole(t, f, 1)
	userOne := createObservationUser(t, f, 1, "observation-owner-one", false, f.user.DepartmentID)
	userTwo := createObservationUser(t, f, 1, "observation-owner-two", false, f.user.DepartmentID)
	for _, user := range []model.User{userOne, userTwo} {
		require.NoError(t, q.Create(&model.UserRole{TenantID: 1, UserID: user.ID, RoleID: role.ID}).Error)
	}
	clientOne, _, err := f.life.Create(f.ctx, gateway.Actor{TenantID: 1, UserID: userOne.ID}, "owner-one", userOne.ID, nil)
	require.NoError(t, err)
	clientTwo, _, err := f.life.Create(f.ctx, gateway.Actor{TenantID: 1, UserID: userTwo.ID}, "owner-two", userTwo.ID, nil)
	require.NoError(t, err)
	oneAt, twoAt := f.now.Add(-time.Hour), f.now.Add(-25*time.Hour)
	observationLog(t, f, 1, clientOne.ID, f.route.ID, oneAt, 200, 10, "owner-one-call")
	observationLog(t, f, 1, clientTwo.ID, f.route.ID, twoAt, 200, 20, "owner-two-call")
	observationLog(t, f, 1, f.client.ID, f.route.ID, oneAt, 200, 15, "platform-admin-call")

	tenantAdmin, adminClient, ownerClient := observationTenant(t, f)
	for _, tc := range []struct {
		user              model.User
		clientID, otherID int64
		trace             string
		at                time.Time
	}{
		{userOne, clientOne.ID, clientTwo.ID, "owner-one-call", oneAt},
		{userTwo, clientTwo.ID, clientOne.ID, "owner-two-call", twoAt},
	} {
		t.Run(tc.user.Username, func(t *testing.T) {
			f.bearer = observationLogin(t, f, tc.user.TenantID, tc.user.Username)
			traceIDs := assertObservationTraces(t, f, tc.trace)
			t.Logf("#1 own traces=%v", traceIDs)
			assertHiddenObservationClient(t, f, tc.otherID)
			assertHiddenObservationClient(t, f, ownerClient.ID)
			t.Log("#8 foreign tenant traces=0; explicit foreign client filter also returns no calls")
			for _, group := range []struct{ name, key string }{
				{"client", strconv.FormatInt(tc.clientID, 10)},
				{"route", strconv.FormatInt(f.route.ID, 10)},
				{"day", tc.at.Format(time.DateOnly)},
			} {
				summary := ownerScopeSummary(t, f, "&group_by="+group.name)
				require.EqualValues(t, len(traceIDs), summary.TotalCalls)
				require.Len(t, summary.Items, 1)
				require.Equal(t, group.key, summary.Items[0].Key)
				require.EqualValues(t, 1, summary.Items[0].Calls)
				t.Logf("#3/#4 %s summary total_calls=%d, key=%s, calls=%d", group.name, summary.TotalCalls, group.key, summary.Items[0].Calls)
			}
			trial, body := f.manage(t, http.MethodPost, resourcePath("api-clients", tc.otherID)+"/try", observationInput(f), "")
			require.Equal(t, http.StatusNotFound, trial.Code, trial.Body.String())
			require.JSONEq(t, "10003", string(body["code"]))
			t.Logf("#5 peer trial HTTP %d code=%s message=%s", trial.Code, body["code"], body["message"])
		})
	}
	var trialCount int64
	require.NoError(t, q.Table("api_call_log").Where("charge_source='manual_test'").Count(&trialCount).Error)
	require.Zero(t, trialCount)
	assertObservationSuperScopes(t, f, platformBearer, tenantAdmin, adminClient, ownerClient)
}

func assertObservationSuperScopes(t *testing.T, f *gatewayHTTPFixture, platformBearer string, tenantAdmin model.User, adminClient, ownerClient gateway.Client) {
	t.Helper()
	f.bearer = observationLogin(t, f, tenantAdmin.TenantID, tenantAdmin.Username)
	traceIDs := assertObservationTraces(t, f, "tenant-admin-call", "tenant-owner-call")
	summary := ownerScopeSummary(t, f, "&group_by=client")
	require.EqualValues(t, len(traceIDs), summary.TotalCalls)
	require.Len(t, summary.Items, 2)
	require.ElementsMatch(t, []string{strconv.FormatInt(adminClient.ID, 10), strconv.FormatInt(ownerClient.ID, 10)},
		[]string{summary.Items[0].Key, summary.Items[1].Key})
	t.Logf("#6 tenant super traces=%v, summary total_calls=%d", traceIDs, summary.TotalCalls)

	f.bearer = platformBearer
	traceIDs = assertObservationTraces(t, f, "owner-one-call", "owner-two-call", "tenant-admin-call", "tenant-owner-call", "platform-admin-call")
	summary = ownerScopeSummary(t, f, "&group_by=client")
	require.EqualValues(t, len(traceIDs), summary.TotalCalls)
	t.Logf("#7 platform super traces=%v, summary total_calls=%d", traceIDs, summary.TotalCalls)
	adminPage := observationPage(t, f, fmt.Sprintf("?client_id=%d", f.client.ID))
	require.EqualValues(t, 1, adminPage.Total)
	require.Len(t, adminPage.List, 1)
	require.Equal(t, "platform-admin-call", adminPage.List[0].TraceID)
	t.Logf("#9 seeded admin client filter total=%d trace=%s", adminPage.Total, adminPage.List[0].TraceID)
}

func observationTenant(t *testing.T, f *gatewayHTTPFixture) (model.User, gateway.Client, gateway.Client) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	tenant := model.Tenant{Code: "observation-owner-foreign", Name: "observation owner foreign", Status: "active", Settings: json.RawMessage(`{}`)}
	require.NoError(t, q.Create(&tenant).Error)
	dept := model.Department{TenantID: tenant.ID, Name: "observation", Path: "1", Status: "active"}
	require.NoError(t, q.Create(&dept).Error)
	tenantAdmin := createObservationUser(t, f, tenant.ID, "observation-tenant-admin", true, dept.ID)
	tenantOwner := createObservationUser(t, f, tenant.ID, "observation-tenant-owner", false, dept.ID)
	adminClient, _, err := f.life.Create(f.ctx, gateway.Actor{TenantID: tenant.ID, UserID: tenantAdmin.ID}, "tenant-admin-client", tenantAdmin.ID, nil)
	require.NoError(t, err)
	ownerClient, _, err := f.life.Create(f.ctx, gateway.Actor{TenantID: tenant.ID, UserID: tenantOwner.ID}, "tenant-owner-client", tenantOwner.ID, nil)
	require.NoError(t, err)
	route := f.route
	route.ID, route.Version = 0, 0
	route, err = f.gate.SaveRoute(f.ctx, gateway.Actor{TenantID: tenant.ID, UserID: tenantAdmin.ID}, route)
	require.NoError(t, err)
	observationLog(t, f, tenant.ID, adminClient.ID, route.ID, f.now.Add(-time.Hour), 200, 30, "tenant-admin-call")
	observationLog(t, f, tenant.ID, ownerClient.ID, route.ID, f.now.Add(-time.Hour), 200, 40, "tenant-owner-call")
	return tenantAdmin, adminClient, ownerClient
}

func assertObservationTraces(t *testing.T, f *gatewayHTTPFixture, want ...string) []string {
	t.Helper()
	page := observationPage(t, f, "?"+observationRange(f))
	require.EqualValues(t, len(want), page.Total)
	traces := make([]string, 0, len(page.List))
	for _, call := range page.List {
		traces = append(traces, call.TraceID)
	}
	require.ElementsMatch(t, want, traces)
	return traces
}

func assertHiddenObservationClient(t *testing.T, f *gatewayHTTPFixture, id int64) {
	t.Helper()
	filter := fmt.Sprintf("&client_id=%d", id)
	page := observationPage(t, f, "?"+observationRange(f)+filter)
	summary := ownerScopeSummary(t, f, "&group_by=client"+filter)
	require.Equal(t, []gateway.CallInfo{}, page.List)
	require.Zero(t, page.Total)
	require.Equal(t, []gateway.CallSummaryItem{}, summary.Items)
	require.Zero(t, summary.TotalCalls)
	t.Logf("#2 client_id=%d: HTTP 200 list=[] total=0; summary items=[] total_calls=0", id)
}

func ownerScopeSummary(t *testing.T, f *gatewayHTTPFixture, filters string) gateway.CallSummary {
	t.Helper()
	w, body := f.manage(t, http.MethodGet, "/api-calls/summary?"+observationRange(f)+filters, nil, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var summary gateway.CallSummary
	require.NoError(t, json.Unmarshal(body["data"], &summary))
	return summary
}

func createObservationReadRole(t *testing.T, f *gatewayHTTPFixture, tenantID int64) model.Role {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	role := model.Role{TenantID: tenantID, Code: "observation_reader", Name: "observation reader", DataScope: "self", Status: "active"}
	require.NoError(t, q.Create(&role).Error)
	var permissions []model.Permission
	require.NoError(t, q.Select("id").Where("tenant_id=? AND code IN ?", tenantID, []string{permission.GatewayCallRead, permission.GatewayClientManage}).Find(&permissions).Error)
	require.Len(t, permissions, 2)
	links := make([]model.RolePermission, 0, len(permissions))
	for _, item := range permissions {
		links = append(links, model.RolePermission{TenantID: tenantID, RoleID: role.ID, PermissionID: item.ID})
	}
	require.NoError(t, q.Create(&links).Error)
	return role
}

func createObservationUser(t *testing.T, f *gatewayHTTPFixture, tenantID int64, username string, isSuper bool, departmentID int64) model.User {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	user := model.User{TenantID: tenantID, Username: username, PasswordHash: f.user.PasswordHash, DepartmentID: departmentID, Status: "active", IsSuper: isSuper}
	require.NoError(t, q.Create(&user).Error)
	return user
}

func observationLogin(t *testing.T, f *gatewayHTTPFixture, tenantID int64, username string) string {
	t.Helper()
	tokens, err := f.identityFixture.service.Login(f.ctx, tenantID, username, f.password, identity.RequestMeta{IP: "192.0.2.1"})
	require.NoError(t, err)
	return tokens.AccessToken
}
