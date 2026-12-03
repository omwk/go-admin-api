package bootstrap

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const rechargeCodesPath = "/recharge-codes"
const rechargeCodesContractPath = "/api/v1/admin" + rechargeCodesPath

func TestBillingCodeListIntegrationStatusPaginationAndContract(t *testing.T) {
	f := newBillingHTTPFixture(t, 0)
	codes := mintCodesForList(t, f, 3, f.now.Add(time.Second), "list-batch")
	w, body := f.manage(t, http.MethodGet, rechargeCodesPath, nil, "")
	require.Equal(t, 200, w.Code, w.Body.String())
	doc := rechargeCodeListContract(t)
	validateOpenAPIResponse(t, doc, rechargeCodesContractPath, "get", 200, w.Body.Bytes())
	assertCodePage(t, body["data"], 3, 1, 20, "unused", codes[2].ID, codes[1].ID, codes[0].ID)
	t.Log("#4 generated=3 listed=3, statuses=[unused unused unused]")

	var data struct{ List []map[string]any }
	require.NoError(t, json.Unmarshal(body["data"], &data))
	for _, row := range data.List {
		require.ElementsMatch(t, []string{"id", "amount_cents", "currency", "status", "created_at", "expires_at", "used_at", "used_by_app_id"}, slices.Collect(maps.Keys(row)))
		require.Nil(t, row["used_at"])
		require.Empty(t, row["used_by_app_id"])
	}
	require.NotRegexp(t, `"[A-Za-z0-9_-]{32,}"`, string(body["data"]))
	for _, code := range codes {
		require.False(t, strings.Contains(string(body["data"]), code.Code), "list must omit the delivered credential")
	}
	t.Logf("#5 data fields=[list page page_size total], item fields=%v, code-shaped strings (32+)=0", slices.Sorted(maps.Keys(data.List[0])))

	w, _ = f.serve(t, f.signed(t, "POST", "/open/v1/recharge-code", "list-redeem", map[string]any{"code": codes[1].Code}))
	require.Equal(t, 200, w.Code, w.Body.String())
	w, body = f.manage(t, "GET", rechargeCodesPath+"?status=used", nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 1, 1, 20, "used", codes[1].ID)
	require.NoError(t, json.Unmarshal(body["data"], &data))
	require.Equal(t, f.client.AppID, data.List[0]["used_by_app_id"])
	require.Equal(t, f.now.Format(time.RFC3339), data.List[0]["used_at"])
	t.Logf("#6 status=used: total=1, ids=[%d]", codes[1].ID)
	w, body = f.manage(t, "GET", rechargeCodesPath+"?status=unused", nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 2, 1, 20, "unused", codes[2].ID, codes[0].ID)
	t.Logf("#6 status=unused: total=2, ids=[%d %d]", codes[2].ID, codes[0].ID)
	w, body = f.manage(t, "GET", rechargeCodesPath+"?status=unused&page=2&page_size=1", nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 2, 2, 1, "unused", codes[0].ID)
	w, body = f.manage(t, "GET", rechargeCodesPath+"?status=unused&page=3&page_size=1", nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 2, 3, 1, "unused")

	f.now = f.now.Add(time.Second)
	w, body = f.manage(t, "GET", rechargeCodesPath+"?status=expired", nil, "")
	require.Equal(t, 200, w.Code)
	validateOpenAPIResponse(t, doc, rechargeCodesContractPath, "get", 200, w.Body.Bytes())
	assertCodePage(t, body["data"], 2, 1, 20, "expired", codes[2].ID, codes[0].ID)
	assertRechargeCodeOrder(t, f, codes[0].ID, codes[2].ID)
	assertRechargeCodeListErrors(t, f, doc)
}

func assertRechargeCodeOrder(t *testing.T, f *billingHTTPFixture, newest, previous int64) {
	t.Helper()
	require.NoError(t, f.database.Exec(f.ctx, "UPDATE recharge_code SET created_at = ? WHERE id = ?", f.now, newest))
	w, body := f.manage(t, "GET", rechargeCodesPath+"?status=&page_size=1", nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 3, 1, 1, "expired", newest)
	w, body = f.manage(t, "GET", rechargeCodesPath+"?status=expired&page=2&page_size=1", nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 2, 2, 1, "expired", previous)
}

func TestBillingCodeListIntegrationTenantIsolation(t *testing.T) {
	f := newBillingHTTPFixture(t, 0)
	owner := f.bearer
	first := mintCodesForList(t, f, 1, time.Time{}, "owner-batch")
	peer := addLoginTenant(t, f.identityFixture, "billing-peer")
	require.NoError(t, f.database.Exec(f.ctx, "UPDATE sys_user SET is_super=true WHERE tenant_id=? AND id=?", peer.TenantID, peer.ID))
	tokens, err := f.identityFixture.service.Login(f.ctx, peer.TenantID, peer.Username, f.password, identity.RequestMeta{})
	require.NoError(t, err)
	f.bearer = tokens.AccessToken
	w, body := f.manage(t, "GET", rechargeCodesPath, nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 0, 1, 20, "")
	second := mintCodesForList(t, f, 1, time.Time{}, "peer-batch")
	w, body = f.manage(t, "GET", rechargeCodesPath, nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 1, 1, 20, "unused", second[0].ID)
	f.bearer = owner
	w, body = f.manage(t, "GET", rechargeCodesPath+"?tenant_id="+strconv.FormatInt(peer.TenantID, 10), nil, "")
	require.Equal(t, 200, w.Code)
	assertCodePage(t, body["data"], 1, 1, 20, "unused", first[0].ID)
	t.Logf("#7 peer tenant %d before mint: total=0; after mint: peer ids=[%d], original tenant ids=[%d]", peer.TenantID, second[0].ID, first[0].ID)
}

func mintCodesForList(t *testing.T, f *billingHTTPFixture, count int, expiresAt time.Time, key string) []billing.CodeDelivery {
	t.Helper()
	input := map[string]any{"amount_cents": 25, "count": count}
	if !expiresAt.IsZero() {
		input["expires_at"] = expiresAt
	}
	w, body := f.manage(t, "POST", rechargeCodesPath, input, key)
	require.Equal(t, 201, w.Code)
	var out []billing.CodeDelivery
	require.NoError(t, json.Unmarshal(body["data"], &out))
	require.Len(t, out, count)
	return out
}

func assertCodePage(t *testing.T, raw json.RawMessage, total, page, size int, status string, ids ...int64) {
	t.Helper()
	var data struct {
		List []struct {
			ID     int64
			Status string
		}
		Total    int
		Page     int
		PageSize int `json:"page_size"`
	}
	require.NoError(t, json.Unmarshal(raw, &data))
	require.Equal(t, total, data.Total)
	require.Equal(t, page, data.Page)
	require.Equal(t, size, data.PageSize)
	require.NotNil(t, data.List)
	require.Len(t, data.List, len(ids))
	for i, item := range data.List {
		require.Equal(t, ids[i], item.ID)
		require.Equal(t, status, item.Status)
	}
}

func rechargeCodeListContract(t *testing.T) contractMap {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "api", "openapi", "billing.yaml"))
	require.NoError(t, err)
	var doc contractMap
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	path := doc["paths"].(contractMap)[rechargeCodesContractPath].(contractMap)
	operation := path["get"].(contractMap)
	require.Equal(t, permission.BillingWalletList, operation["x-permission"])
	postOperation := path["post"].(contractMap)
	require.Equal(t, permission.BillingWalletRecharge, postOperation["x-permission"])
	var names []string
	for _, param := range operation["parameters"].([]any) {
		names = append(names, resolveContract(t, doc, param.(contractMap))["name"].(string))
	}
	require.ElementsMatch(t, []string{"status", "page", "page_size"}, names)
	return doc
}

func assertRechargeCodeListErrors(t *testing.T, f *billingHTTPFixture, doc contractMap) {
	t.Helper()
	for _, query := range []string{"status=unknown", "page=bad", "page=0", "page_size=101"} {
		w, _ := f.manage(t, "GET", rechargeCodesPath+"?"+query, nil, "")
		require.Equal(t, 400, w.Code, query)
		validateOpenAPIResponse(t, doc, rechargeCodesContractPath, "get", 400, w.Body.Bytes())
	}
	f.bearer = f.login(t).AccessToken
	w, _ := f.manage(t, "GET", rechargeCodesPath, nil, "")
	require.Equal(t, 403, w.Code)
	validateOpenAPIResponse(t, doc, rechargeCodesContractPath, "get", 403, w.Body.Bytes())
	f.bearer = ""
	w, _ = f.manage(t, "GET", rechargeCodesPath, nil, "")
	require.Equal(t, 401, w.Code)
	validateOpenAPIResponse(t, doc, rechargeCodesContractPath, "get", 401, w.Body.Bytes())
	t.Log("#8 OpenAPI GET route, permission, query parameters and actual 200/400/401/403 schemas match")
}
