package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/omwk/go-admin-api/internal/kernel/audit"
	"github.com/omwk/go-admin-api/internal/modules/connector"
	"github.com/omwk/go-admin-api/internal/modules/ingestion"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/omwk/go-admin-api/internal/modules/order"
	"github.com/omwk/go-admin-api/internal/modules/shop"
	shopmodel "github.com/omwk/go-admin-api/internal/modules/shop/model"
	syncmodule "github.com/omwk/go-admin-api/internal/modules/sync"
	"github.com/omwk/go-admin-api/internal/modules/sync/repo"
	"github.com/omwk/go-admin-api/internal/testenv"
	"github.com/stretchr/testify/require"
)

const standardOrderResponse = `{"data":[{
  "external_order_id":"A-1001","order_no":"SO-1001","lifecycle_status":"paid",
  "fulfillment_status":"unshipped","payment_status":"paid","after_sales_status":"none",
  "cancel_status":"none","platform_status":"PAID","currency":"CNY",
  "goods_amount_cents":12000,"shipping_fee_cents":900,"discount_cents":0,
  "total_amount_cents":12900,"paid_amount_cents":12900,"refunded_amount_cents":0,
  "payment_settled":false,"placed_at":"2026-12-01T10:00:00Z","items_complete":true,
  "items_has_more":false,"items_expected_count":1,"items_empty_confirmed":false,
  "allocation_source":"platform","items":[{
    "external_item_id":"SKU-1","title":"示例商品","currency":"CNY","price_cents":6000,
    "qty":2,"discount_cents":0,"amount_cents":12000,"order_discount_cents":0,"refund_status":"none"
  }]
}],"next":null}`

func TestSyncStandardOrderMappingMatchesCanonicalSnapshot(t *testing.T) {
	program, err := ingestion.Compile([]byte(standardOrderMapping))
	require.NoError(t, err)
	var page struct{ Data []json.RawMessage }
	require.NoError(t, json.Unmarshal([]byte(standardOrderResponse), &page))
	require.Len(t, page.Data, 1)
	mapped, problems, err := program.ApplyMapped(page.Data[0], ingestion.Mapped{ExternalID: "A-1001"})
	require.NoError(t, err)
	require.Empty(t, problems)
	require.Empty(t, (order.ResourceHandler{}).Validate(mapped))
}

type standardSyncFixture struct {
	*integrationHTTPFixture
	engine   *syncmodule.Orchestrator
	platform int64
	calls    atomic.Int32
}

func newStandardSyncFixture(t *testing.T) *standardSyncFixture {
	t.Helper()
	f := &standardSyncFixture{integrationHTTPFixture: newIntegrationHTTPFixture(t, true)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		if r.URL.Path != "/orders" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if _, err := fmt.Fprint(w, standardOrderResponse); err != nil {
			t.Error("failed to send standard order fixture")
		}
	}))
	t.Cleanup(server.Close)
	actor := integration.Actor{TenantID: f.actor.User.TenantID, UserID: f.actor.User.ID}
	definition, err := f.service.Create(f.ctx, actor, integration.Input{Name: "standard ERP", BaseURL: server.URL, AuthType: "none"})
	require.NoError(t, err)
	_, err = f.service.SaveEndpoint(f.ctx, actor, definition.ID, 0, integration.EndpointInput{
		Code: "orders", Name: "Orders", Path: "/orders", Method: http.MethodGet, Resource: "order",
		ExternalIDPath: "external_order_id", PaginationMode: "cursor", CursorPath: "next",
	})
	require.NoError(t, err)
	f.platform = readIntegrationPlatform(f.ctx, t, &integrationStore{database: f.database}, definition.ID).ID
	shops, err := shop.NewService(newShopStore(f.database), f.adminFixture.store.Authorize)
	require.NoError(t, err)
	shops.UseIdempotency(newIdempotencyStore(f.database), func(ctx context.Context, event audit.Event) error {
		return RecordAudit(ctx, f.database, event)
	})
	require.NoError(t, shop.RegisterRoutes(f.router, f.identityFixture.service, f.profiles, shops))
	registry := connector.NewRegistry()
	registry.WithResolver(f.service)
	engine, store, err := buildSyncRuntime(f.database, f.redis.cache, &unsetIntegrationShopCredentials{}, registry, testenv.Timeouts(t).Sync, f.sealer)
	require.NoError(t, err)
	f.engine = engine
	management, err := syncmodule.NewManagement(store, engine)
	require.NoError(t, err)
	require.NoError(t, syncmodule.RegisterRoutes(f.router, f.identityFixture.service, f.profiles, management))
	return f
}

func (f *standardSyncFixture) createShop(t *testing.T, platform int64, externalID, key string) shop.View {
	t.Helper()
	body, err := json.Marshal(shop.CreateRequest{PlatformID: platform, Name: externalID, ExternalShopID: externalID, Timezone: "UTC", Currency: "CNY"})
	require.NoError(t, err)
	response := f.command(http.MethodPost, "/shops", string(body), key)
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	var envelope shopHTTPEnvelope
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &envelope))
	var view shop.View
	require.NoError(t, json.Unmarshal(envelope.Data, &view))
	return view
}

func (f *standardSyncFixture) command(method, path, body, key string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/v1/admin"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.bearer)
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	response := httptest.NewRecorder()
	f.router.ServeHTTP(response, req)
	return response
}

func TestSyncStandardOrderIntegrationProvisioning(t *testing.T) {
	f := newStandardSyncFixture(t)
	first := f.createShop(t, f.platform, "standard-shop", "standard-create")
	repeated := f.createShop(t, f.platform, "standard-shop", "standard-create")
	require.Equal(t, first.ID, repeated.ID)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var job struct {
		ID           int64
		ResourceType string
		Enabled      bool
		Cron         string
		Options      json.RawMessage
	}
	require.NoError(t, q.Table("sync_job").Select("id,resource_type,enabled,cron,options").Where("shop_id=?", first.ID).Take(&job).Error)
	require.Equal(t, "order", job.ResourceType)
	require.False(t, job.Enabled)
	require.Equal(t, "*/30 * * * *", job.Cron)
	require.JSONEq(t, `{"page_size":50}`, string(job.Options))
	var count int64
	require.NoError(t, q.Table("sync_job").Where("shop_id=?", first.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	var platform shopmodel.Platform
	require.NoError(t, q.Select("id").Where("code='shopee'").Take(&platform).Error)
	global := f.createShop(t, platform.ID, "global-shop", "")
	require.NoError(t, q.Table("sync_job").Where("shop_id=?", global.ID).Count(&count).Error)
	require.Zero(t, count)
	version := f.activeMapping(t)
	require.JSONEq(t, standardOrderMapping, string(version.Spec))
	program, err := ingestion.Compile(version.Spec)
	require.NoError(t, err)
	require.Equal(t, program.Checksum, version.Checksum)
	require.Equal(t, "active", version.ProfileStatus)
	require.Equal(t, "published", version.VersionStatus)
	var spec ingestion.Spec
	require.NoError(t, json.Unmarshal(version.Spec, &spec))
	spec.Fields[1].Source = "$.custom_order_no"
	custom, err := json.Marshal(spec)
	require.NoError(t, err)
	customProgram, err := ingestion.Compile(custom)
	require.NoError(t, err)
	require.NoError(t, f.database.Exec(f.ctx, "UPDATE mapping_version SET spec=?::jsonb, checksum=?, note=? WHERE id=?", string(custom), customProgram.Checksum, "retained user mapping", version.VersionID))
	second := f.createShop(t, f.platform, "another-standard-shop", "")
	require.NotEqual(t, first.ID, second.ID)
	kept := f.activeMapping(t)
	require.Equal(t, version.VersionID, kept.VersionID)
	require.Equal(t, "retained user mapping", kept.Note)
	require.Equal(t, customProgram.Checksum, kept.Checksum)
	require.JSONEq(t, string(custom), string(kept.Spec))
	require.NoError(t, q.Table("mapping_version").Where("profile_id=?", version.ProfileID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.Zero(t, f.calls.Load())
	t.Logf("#1–3 job=%d enabled=%t cron=%q options=%s replay shop=%d; Shopee jobs=0", job.ID, job.Enabled, job.Cron, job.Options, repeated.ID)
	t.Logf("#4–5 profile=%d active_version=%d status=%s/%s checksum=%s; second shop preserved mapping and note", version.ProfileID, version.VersionID, version.ProfileStatus, version.VersionStatus, version.Checksum)
}

func TestSyncStandardOrderIntegrationProvisioningRollsBack(t *testing.T) {
	f := newStandardSyncFixture(t)
	require.NoError(t, f.database.Exec(f.ctx, "ALTER TABLE sync_job ADD CONSTRAINT reject_order_setup CHECK (resource_type <> 'order')"))
	body, err := json.Marshal(shop.CreateRequest{PlatformID: f.platform, Name: "rollback shop", ExternalShopID: "rollback", Timezone: "UTC", Currency: "CNY"})
	require.NoError(t, err)
	for _, key := range []string{"", "failed-standard-setup"} {
		response := f.command(http.MethodPost, "/shops", string(body), key)
		require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
	}
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	for _, table := range []string{"shop", "mapping_profile", "mapping_version", "sync_job", "idempotency_key"} {
		var count int64
		require.NoError(t, q.Table(table).Count(&count).Error)
		require.Zero(t, count, table)
	}
	require.Zero(t, f.calls.Load())
}

type standardMappingRow struct {
	ProfileID, VersionID               int64
	ProfileStatus, VersionStatus, Note string
	Spec                               json.RawMessage
	Checksum                           string
}

func (f *standardSyncFixture) activeMapping(t *testing.T) standardMappingRow {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var row standardMappingRow
	require.NoError(t, q.Table("mapping_profile p").Select("p.id AS profile_id,v.id AS version_id,p.status AS profile_status,v.status AS version_status,v.note,v.spec,v.checksum").
		Joins("JOIN mapping_version v ON v.id=p.active_version_id AND v.profile_id=p.id AND v.tenant_id=p.tenant_id").
		Where("p.tenant_id=? AND p.platform_id=? AND p.resource_type='order'", f.actor.User.TenantID, f.platform).Take(&row).Error)
	return row
}

func (f *standardSyncFixture) jobPath(t *testing.T, shopID int64) (int64, string) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var job int64
	require.NoError(t, q.Table("sync_job").Select("id").Where("shop_id=? AND resource_type='order'", shopID).Take(&job).Error)
	return job, fmt.Sprintf("/sync-jobs/%d", job)
}

func decodeStandardData[T any](t *testing.T, response *httptest.ResponseRecorder, status int) T {
	t.Helper()
	require.Equal(t, status, response.Code, response.Body.String())
	var envelope shopHTTPEnvelope
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &envelope))
	require.Zero(t, envelope.Code)
	var value T
	require.NoError(t, json.Unmarshal(envelope.Data, &value))
	return value
}

func TestSyncStandardOrderIntegrationManagementAndRun(t *testing.T) {
	f := newStandardSyncFixture(t)
	shop := f.createShop(t, f.platform, "standard-run-shop", "")
	jobID, path := f.jobPath(t, shop.ID)
	assertStandardJobUpdate(t, f, jobID, path)
	_, err := f.engine.StartRun(f.ctx, jobID, "cron")
	require.Error(t, err)
	run := decodeStandardData[repo.Run](t, f.command(http.MethodPost, path+"/run", "", ""), http.StatusCreated)
	require.Equal(t, "manual", run.Trigger)
	require.NoError(t, f.engine.ExecuteDispatch(f.ctx, jobID, run.ID, f.actor.User.TenantID, run.Stats.Dispatch))
	run = decodeStandardData[repo.Run](t, f.command(http.MethodGet, fmt.Sprintf("/sync-runs/%d", run.ID), "", ""), http.StatusOK)
	require.Equal(t, "success", run.Status)
	require.Equal(t, 1, run.Stats.Fetched)
	require.Equal(t, 1, run.Stats.Created)
	require.EqualValues(t, 1, f.calls.Load())
	assertStandardOrderRows(t, f, shop.ID, run)
	version := f.activeMapping(t)
	require.Equal(t, version.VersionID, run.Stats.MappingVersion)
	require.NoError(t, f.database.Exec(f.ctx, "UPDATE mapping_profile SET active_version_id=NULL WHERE id=?", version.ProfileID))
	missing := f.command(http.MethodPost, path+"/run", "", "")
	require.Equal(t, http.StatusConflict, missing.Code, missing.Body.String())
	require.Contains(t, missing.Body.String(), "该平台缺少 order 映射配置")
	require.EqualValues(t, 1, f.calls.Load())
	t.Logf("#8 manual POST=201 and worker status=%s while schedule is disabled", run.Status)
	t.Logf("#9 HTTP %d %s", missing.Code, missing.Body.String())
	t.Logf("#10 fixture=%s\nspec=%s", standardOrderResponse, standardOrderMapping)
	template := f.template(t, "standard-sync-foreign")
	foreign := f.provision(t, template.ID, "standard-sync-foreign")
	tokens, _ := f.accept(t, foreign, "standard-sync-foreign-admin")
	f.bearer = tokens.AccessToken
	update := f.command(http.MethodPut, path, `{"enabled":true}`, "")
	trigger := f.command(http.MethodPost, path+"/run", "", "")
	require.Equal(t, http.StatusNotFound, update.Code, update.Body.String())
	require.Equal(t, http.StatusNotFound, trigger.Code, trigger.Body.String())
	t.Logf("#12 foreign PUT=%d run=%d", update.Code, trigger.Code)
}

func assertStandardJobUpdate(t *testing.T, f *standardSyncFixture, jobID int64, path string) {
	t.Helper()
	schedule := NewScheduleStore(f.database)
	before, err := schedule.ListEnabledJobs(f.ctx, 1)
	require.NoError(t, err)
	require.Empty(t, before)
	body := `{"enabled":true,"cron":"*/15 * * * *","options":{"page_size":25}}`
	enabled := decodeStandardData[repo.JobView](t, f.command(http.MethodPut, path, body, "enable-standard"), http.StatusOK)
	require.Equal(t, enabled, decodeStandardData[repo.JobView](t, f.command(http.MethodPut, path, body, "enable-standard"), http.StatusOK))
	require.True(t, enabled.Enabled)
	require.Equal(t, "*/15 * * * *", enabled.Cron)
	listed, err := schedule.ListEnabledJobs(f.ctx, 1)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, jobID, listed[0].JobID)
	t.Logf("#6 PUT=200, scheduler=%+v", listed[0])
	for _, invalid := range []string{`{"enabled":true,"cron":"@hourly"}`, `{"enabled":true,"cron":"65 * * * *"}`, `{"cron":"*/15 * * * *"}`, `{"enabled":true,"options":{"_scheduler":{}}}`} {
		response := f.command(http.MethodPut, path, invalid, "")
		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
	}
	t.Log("#7 invalid cron and invalid body returned 400")
	disabled := decodeStandardData[repo.JobView](t, f.command(http.MethodPut, path, `{"enabled":false}`, ""), http.StatusOK)
	require.False(t, disabled.Enabled)
	require.Equal(t, enabled.Cron, disabled.Cron)
	listed, err = schedule.ListEnabledJobs(f.ctx, 1)
	require.NoError(t, err)
	require.Empty(t, listed)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var options json.RawMessage
	require.NoError(t, q.Raw("SELECT options FROM sync_job WHERE id=?", jobID).Row().Scan(&options))
	require.JSONEq(t, `{"page_size":25}`, string(options))
	var count int64
	require.NoError(t, q.Table("audit_log").Where("tenant_id=1 AND action='sync.job.update' AND resource_id=?", itoa(jobID)).Count(&count).Error)
	require.EqualValues(t, 2, count)
	t.Logf("#11 sync.job.update rows=%d after enable, idempotent replay, invalid requests and disable", count)
}

func assertStandardOrderRows(t *testing.T, f *standardSyncFixture, shopID int64, run repo.Run) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var orders []order.Order
	require.NoError(t, q.Table("sales_order").Select("id,external_order_id,order_no,currency,goods_amount_cents,shipping_fee_cents,discount_cents,total_amount_cents,paid_amount_cents,refunded_amount_cents,item_count").
		Where("tenant_id=? AND shop_id=?", run.TenantID, shopID).Find(&orders).Error)
	require.Len(t, orders, 1)
	header := orders[0]
	require.Equal(t, "A-1001", header.ExternalOrderID)
	require.Equal(t, "SO-1001", header.OrderNo)
	require.Equal(t, "CNY", header.Currency)
	require.Equal(t, order.Money{GoodsAmountCents: 12000, ShippingFeeCents: 900, TotalAmountCents: 12900, PaidAmountCents: 12900}, header.Money)
	require.EqualValues(t, 1, header.ItemCount)
	var items []order.Item
	require.NoError(t, q.Model(&order.Item{}).Select("order_id,external_item_id,title,currency,price_cents,qty,discount_cents,amount_cents,order_discount_cents,allocation_source,refund_status").
		Where("tenant_id=? AND order_id=?", run.TenantID, header.ID).Find(&items).Error)
	require.Len(t, items, 1)
	item := items[0]
	require.Equal(t, order.Item{OrderID: header.ID, ExternalItemID: "SKU-1", Title: "示例商品", Currency: "CNY", PriceCents: 6000,
		Qty: 2, AmountCents: 12000, AllocationSource: "platform", RefundStatus: "none"}, item)
	t.Logf("#10 sync_run id=%d job_id=%d trigger=%s status=%s fetched=%d created=%d mapping_version_id=%d", run.ID, run.JobID, run.Trigger, run.Status, run.Stats.Fetched, run.Stats.Created, run.Stats.MappingVersion)
	t.Logf("#10 sales_order rows=%d id=%d external_order_id=%s order_no=%s currency=%s money=%+v item_count=%d", len(orders), header.ID, header.ExternalOrderID, header.OrderNo, header.Currency, header.Money, header.ItemCount)
	t.Logf("#10 order_item rows=%d order_id=%d external_item_id=%s title=%q currency=%s price_cents=%d qty=%d discount_cents=%d amount_cents=%d order_discount_cents=%d allocation_source=%s refund_status=%s",
		len(items), item.OrderID, item.ExternalItemID, item.Title, item.Currency, item.PriceCents, item.Qty, item.DiscountCents, item.AmountCents, item.OrderDiscountCents, item.AllocationSource, item.RefundStatus)
}
