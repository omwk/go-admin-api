package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/scope"
	"github.com/omwk/go-admin-api/internal/modules/connector"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/omwk/go-admin-api/internal/modules/shop"
	"github.com/omwk/go-admin-api/internal/testenv"
	"github.com/stretchr/testify/require"
)

type integrationPlatformRow struct {
	ID                     int64
	Name, AuthType, Status string
	Capabilities           json.RawMessage
}

func readIntegrationPlatform(ctx context.Context, t *testing.T, store *integrationStore, id int64) integrationPlatformRow {
	t.Helper()
	q, cancel := store.database.WithContext(ctx)
	defer cancel()
	var platform integrationPlatformRow
	require.NoError(t, q.Table("platform").Select("id,name,auth_type,status,capabilities").Where("code=?", integration.PlatformCode(id)).Take(&platform).Error)
	return platform
}

func TestSyncIntegrationPlatformProjectionAndTenantScope(t *testing.T) {
	f := newIntegrationHTTPFixture(t, false)
	store := &integrationStore{database: f.database}
	response, envelope := f.request(t, http.MethodPost, "/integrations", f.input("ERP", "https://1.1.1.1"))
	require.Equal(t, http.StatusCreated, response.Code)
	var definition integration.View
	require.NoError(t, json.Unmarshal(envelope.Data, &definition))
	base := "/integrations/" + strconv.FormatInt(definition.ID, 10)
	initial := readIntegrationPlatform(f.ctx, t, store, definition.ID)
	require.Equal(t, "bearer", initial.AuthType)
	require.JSONEq(t, `{"resources":[],"token_refresh":false}`, string(initial.Capabilities))
	input := integration.EndpointInput{Code: "orders", Name: "Orders", Method: http.MethodGet, Path: "/orders", Resource: "order", ItemsPath: "result.rows", ExternalIDPath: "id"}
	body := map[string]any{"code": input.Code, "name": input.Name, "method": input.Method, "path": input.Path,
		"resource": input.Resource, "items_path": input.ItemsPath, "external_id_path": input.ExternalIDPath}
	response, envelope = f.request(t, http.MethodPost, base+"/endpoints", body)
	require.Equal(t, http.StatusCreated, response.Code)
	var endpoint integration.Endpoint
	require.NoError(t, json.Unmarshal(envelope.Data, &endpoint))
	require.Equal(t, input.Resource, endpoint.Resource)
	require.Equal(t, input.ItemsPath, endpoint.ItemsPath)
	require.Equal(t, input.ExternalIDPath, endpoint.ExternalIDPath)
	platform := readIntegrationPlatform(f.ctx, t, store, definition.ID)
	require.Equal(t, initial.ID, platform.ID)
	require.JSONEq(t, `{"resources":["order"],"token_refresh":false}`, string(platform.Capabilities))
	body["code"] = "dup"
	response, _ = f.request(t, http.MethodPost, base+"/endpoints", body)
	require.Equal(t, http.StatusConflict, response.Code)
	t.Logf("platform auth_type=%s, resources=[order], duplicate endpoint HTTP=%d", platform.AuthType, response.Code)
	verifyIntegrationResolver(t, f, definition.ID)
	verifyIntegrationPlatformTeardown(t, f, store, definition.ID, endpoint, input, platform.ID)
}

func verifyIntegrationResolver(t *testing.T, f *integrationHTTPFixture, id int64) {
	t.Helper()
	registry := connector.NewRegistry()
	registry.WithResolver(f.service)
	resolve := func(tenant int64, code string, found bool) connector.Platform {
		t.Helper()
		access, err := scope.IssueWorkAccess(scope.BootstrapIssuer{}, tenant, 1, 1, 1, "order", 1, 1, []string{"credential.use"})
		require.NoError(t, err)
		platform, ok, err := registry.Resolve(scope.WithWorkAccess(f.ctx, access), code)
		require.NoError(t, err)
		require.Equal(t, found, ok)
		return platform
	}
	code := integration.PlatformCode(id)
	platform := resolve(1, code, true)
	require.IsType(t, &integration.SyncAdapter{}, platform)
	require.Equal(t, []connector.ResourceType{connector.ResourceOrder}, platform.Capabilities().Resources)
	require.False(t, platform == resolve(1, code, true))
	require.Nil(t, resolve(1, "missing", false))
	require.Nil(t, resolve(2, code, false))
	_, ok := registry.Get(code)
	require.False(t, ok)
	t.Log("owner resolved a fresh SyncAdapter; unknown code and other tenant missed; static Get missed")
}

func verifyIntegrationPlatformTeardown(t *testing.T, f *integrationHTTPFixture, store *integrationStore, integrationID int64, endpoint integration.Endpoint, input integration.EndpointInput, platformID int64) {
	t.Helper()
	actor := integration.Actor{TenantID: 1, UserID: f.actor.User.ID}
	_, err := f.service.Update(f.ctx, actor, integrationID, integration.UpdateInput{Name: "renamed", BaseURL: "https://1.1.1.1"})
	require.NoError(t, err)
	require.Equal(t, "renamed", readIntegrationPlatform(f.ctx, t, store, integrationID).Name)
	input.Code, input.Status = endpoint.Code, "disabled"
	_, err = f.service.SaveEndpoint(f.ctx, actor, integrationID, endpoint.ID, input)
	require.NoError(t, err)
	require.JSONEq(t, `{"resources":[],"token_refresh":false}`, string(readIntegrationPlatform(f.ctx, t, store, integrationID).Capabilities))
	input.Code, input.Status = "replacement", "active"
	replacement, err := f.service.SaveEndpoint(f.ctx, actor, integrationID, 0, input)
	require.NoError(t, err)
	require.NoError(t, f.service.DeleteEndpoint(f.ctx, actor, integrationID, replacement.ID))
	require.NoError(t, f.service.DeleteEndpoint(f.ctx, actor, integrationID, endpoint.ID))
	require.JSONEq(t, `{"resources":[],"token_refresh":false}`, string(readIntegrationPlatform(f.ctx, t, store, integrationID).Capabilities))
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	row := map[string]any{"platform_id": platformID, "tenant_id": 1, "name": "integration shop", "external_shop_id": "integration-shop",
		"owner_user_id": f.actor.User.ID, "dept_id": f.actor.User.DepartmentID, "currency": "CNY", "timezone": "UTC"}
	require.NoError(t, q.Table("shop").Create(row).Error)
	var shopID int64
	require.NoError(t, q.Table("shop").Select("id").Where("tenant_id=1 AND platform_id=?", platformID).Take(&shopID).Error)
	require.NoError(t, f.service.Delete(f.ctx, actor, integrationID))
	final := readIntegrationPlatform(f.ctx, t, store, integrationID)
	require.Equal(t, platformID, final.ID)
	require.Equal(t, "disabled", final.Status)
	shopView, err := newShopStore(f.database).Shop(f.ctx, 1, shopID)
	require.NoError(t, err)
	require.Equal(t, platformID, shopView.Shop.PlatformID)
	t.Logf("platform id=%d status=%s; existing shop id=%d remains readable", platformID, final.Status, shopID)
}

type unsetIntegrationShopCredentials struct{ calls int }

func (p *unsetIntegrationShopCredentials) UseCredential(context.Context, scope.WorkAccess) (shop.CredentialDTO, error) {
	p.calls++
	return shop.CredentialDTO{}, errors.New("unexpected shop credential use")
}

func attachIntegrationOrderSync(t *testing.T, f *syncFixture, baseURL, authType string, credentials map[string]string) *unsetIntegrationShopCredentials {
	t.Helper()
	store := &integrationStore{database: f.database}
	service, err := integration.NewService(store, f.sealer, true, time.Now)
	require.NoError(t, err)
	actor := integration.Actor{TenantID: f.actor.TenantID, UserID: f.actor.UserID}
	def, err := service.Create(f.ctx, actor, integration.Input{Name: "integration orders", BaseURL: baseURL, AuthType: authType, Credentials: credentials,
		Headers: map[string]string{"X-Integration-Test": "integration"}})
	require.NoError(t, err)
	_, err = service.SaveEndpoint(f.ctx, actor, def.ID, 0, integration.EndpointInput{Code: "orders", Name: "Orders", Method: http.MethodGet, Path: "/orders",
		Headers:  map[string]string{"X-Endpoint-Test": "endpoint"},
		Resource: "order", ExternalIDPath: "external_order_id", PaginationMode: "cursor", CursorPath: "next"})
	require.NoError(t, err)
	platform := readIntegrationPlatform(f.ctx, t, store, def.ID)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	row := f.shop
	row.ID, row.PlatformID, row.ExternalShopID = 0, platform.ID, "integration-order-shop"
	require.NoError(t, q.Table("shop").Create(&row).Error)
	f.shop = row
	require.NoError(t, q.Table("sync_job").Where("id=?", f.jobID).Update("shop_id", row.ID).Error)
	require.NoError(t, q.Table("mapping_profile").Where("id IN (SELECT profile_id FROM mapping_version WHERE id=?)", f.mappingID).Update("platform_id", platform.ID).Error)
	registry := connector.NewRegistry()
	registry.WithResolver(service)
	spy := &unsetIntegrationShopCredentials{}
	f.engine, f.engineStore, err = buildSyncRuntime(f.database, f.redis.cache, spy, registry, testenv.Timeouts(t).Sync, f.sealer)
	require.NoError(t, err)
	return spy
}

func TestSyncIntegrationConfiguredOrdersPersistThroughEngine(t *testing.T) {
	f, _ := newOrderSyncFixture(t, 0)
	credential := f.randomValue(t)
	payload := orderDetailPayload(t, "external-01", 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/orders" || r.Header.Get("Authorization") != "Bearer "+credential || r.Header.Get("X-Integration-Test") != "integration" || r.Header.Get("X-Endpoint-Test") != "endpoint" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		t.Logf("httptest received headers X-Integration-Test=%q X-Endpoint-Test=%q Authorization=%q", r.Header.Get("X-Integration-Test"), r.Header.Get("X-Endpoint-Test"), "configured bearer")
		if _, err := fmt.Fprintf(w, `{"data":[%s]}`, payload); err != nil {
			t.Error("failed to send order response")
		}
	}))
	defer server.Close()
	spy := attachIntegrationOrderSync(t, f, server.URL, "bearer", map[string]string{"token": credential})
	run := f.run(t)
	f.execute(t, run)
	run = f.readRun(t, run.ID)
	runs := orderTableCount(t, f, "sync_run", "status='success'")
	orders := orderTableCount(t, f, "sales_order", "true")
	require.Equal(t, "success", run.Status, "%+v", run.Stats)
	require.Equal(t, 1, run.Stats.Fetched)
	require.Equal(t, 1, run.Stats.Created)
	require.EqualValues(t, 1, runs)
	require.EqualValues(t, 1, orders)
	require.Zero(t, spy.calls)
	require.Zero(t, orderTableCount(t, f, "shop_credential", "true"))
	t.Logf("sync_run success count=%d id=%d fetched=%d created=%d; sales_order count=%d; shop_credential calls=%d", runs, run.ID, run.Stats.Fetched, run.Stats.Created, orders, spy.calls)
}

func TestSyncIntegrationRepeatedCursorStopsAcrossPageSlices(t *testing.T) {
	f, _ := newOrderSyncFixture(t, 0)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if _, err := fmt.Fprint(w, `{"data":[{"missing":"external ID"}],"next":"repeat"}`); err != nil {
			t.Error("failed to send repeated cursor")
		}
	}))
	defer server.Close()
	spy := attachIntegrationOrderSync(t, f, server.URL, "none", nil)
	require.NoError(t, f.database.Exec(f.ctx, "UPDATE sync_job SET options=jsonb_set(options,'{max_pages_per_run}','1') WHERE id=?", f.jobID))
	job, err := f.engineStore.ResolveJob(f.ctx, f.jobID)
	require.NoError(t, err)
	require.Equal(t, 1, job.MaxPages)
	run := f.run(t)
	f.execute(t, run)
	require.LessOrEqual(t, int(calls.Load()), job.MaxPages)
	run = f.readRun(t, run.ID)
	require.True(t, run.Stats.Pending)
	require.Equal(t, 1, run.Stats.Sequence)
	before := int(calls.Load())
	f.execute(t, run)
	run = f.readRun(t, run.ID)
	require.LessOrEqual(t, int(calls.Load())-before, job.MaxPages)
	require.EqualValues(t, 2, calls.Load())
	require.Equal(t, "failed", run.Status)
	require.Equal(t, "invalid_cursor", run.ErrorCode)
	require.False(t, run.Stats.Pending)
	require.Zero(t, spy.calls)
	t.Logf("Job.MaxPages=%d, requests per execution=%d/%d, sync_run status=%s error_code=%s", job.MaxPages, before, int(calls.Load())-before, run.Status, run.ErrorCode)
}

func TestSyncIntegrationRejectedAuthDoesNotBlockOnShopCredential(t *testing.T) {
	f, _ := newOrderSyncFixture(t, 0)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	spy := attachIntegrationOrderSync(t, f, server.URL, "bearer", map[string]string{"token": f.randomValue(t)})
	run := f.run(t)
	f.execute(t, run)
	run = f.readRun(t, run.ID)
	require.Equal(t, "failed", run.Status)
	require.Equal(t, "credential_expired", run.ErrorCode)
	require.False(t, run.Stats.Pending)
	require.Zero(t, spy.calls)
	require.Zero(t, orderTableCount(t, f, "shop_credential", "true"))
}
