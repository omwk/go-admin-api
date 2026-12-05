package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/crypto"
	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
	"github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/portal"
	"github.com/stretchr/testify/require"
)

func TestGatewayPortalAPIIntegrationOwnerScopeAndSecretDelivery(t *testing.T) {
	// BE-IDN-055: portal access is login-only, owner-scoped, and only secret issuance returns plaintext.
	f := newGatewayHTTPFixture(t)
	money, err := billing.NewService(&billingStore{database: f.database}, func() time.Time { return f.now })
	require.NoError(t, err)
	observations, err := gateway.NewObservationService(f.gate, func() time.Time { return f.now }, 1, func(context.Context) (*gateway.OpenHandler, func() error, error) {
		return f.trialOpen, func() error { return nil }, nil
	})
	require.NoError(t, err)
	service, err := portal.NewService(&portalStore{database: f.database}, money, f.life, f.gate, observations)
	require.NoError(t, err)
	require.NoError(t, portal.RegisterRoutes(f.router, f.identityFixture.service, service, newIdempotencyStore(f.database), ""))

	owner := createObservationUser(t, f, 1, "portal-owner", false, f.user.DepartmentID)
	peer := createObservationUser(t, f, 1, "portal-peer", false, f.user.DepartmentID)
	f.bearer = observationLogin(t, f, owner.TenantID, owner.Username)
	assertPortalAccount(t, f)
	assertPortalBilling(t, f, money, owner)
	client := assertPortalKeyLifecycle(t, f)
	foreignClient, foreignKey := createPortalPeerKey(t, f, peer)
	assertPortalUsage(t, f, owner, peer, client, foreignClient)
	f.bearer = observationLogin(t, f, owner.TenantID, owner.Username)
	assertPortalForeignKeyAccess(t, f, foreignClient, foreignKey)
	assertPortalHistoricalSecretRevocation(t, f, owner, client)
	assertPortalKeyLimit(t, f, client.Client.ID)
	assertPortalNoRoleAccess(t, f, owner.ID, owner.TenantID)
}

type portalIssued struct {
	Client struct {
		ID    int64  `json:"id"`
		AppID string `json:"app_id"`
	} `json:"client"`
	Key struct {
		ID     int64  `json:"id"`
		Secret string `json:"secret"`
		Prefix string `json:"prefix"`
	} `json:"key"`
}

func assertPortalAccount(t *testing.T, f *gatewayHTTPFixture) {
	t.Helper()
	accountResponse, account := portalRequest(t, f, http.MethodGet, "/api/v1/portal/account", nil)
	require.Equal(t, http.StatusOK, accountResponse.Code, accountResponse.Body.String())
	var accountData struct {
		AccountID    int64 `json:"account_id"`
		BalanceCents int64 `json:"balance_cents"`
	}
	require.NoError(t, json.Unmarshal(account["data"], &accountData))
	require.Positive(t, accountData.AccountID)
	require.Zero(t, accountData.BalanceCents)
	t.Logf("#1 GET account HTTP %d created account_id=%d with zero balance", accountResponse.Code, accountData.AccountID)
}

func assertPortalKeyLifecycle(t *testing.T, f *gatewayHTTPFixture) portalIssued {
	t.Helper()
	create := map[string]any{"name": "portal-key"}
	createResponse, created := portalRequest(t, f, http.MethodPost, "/api/v1/portal/keys", create, "create-key")
	require.Equal(t, http.StatusCreated, createResponse.Code)
	require.Equal(t, "no-store", createResponse.Header().Get("Cache-Control"))
	var createdData portalIssued
	require.NoError(t, json.Unmarshal(created["data"], &createdData))
	require.NotEmpty(t, createdData.Key.Secret)
	require.NotEmpty(t, createdData.Key.Prefix)
	t.Logf("#2 POST keys HTTP %d data={client:{id:%d,app_id:%q},key:{id:%d,secret:[redacted],prefix:[redacted]}} Cache-Control=no-store", createResponse.Code, createdData.Client.ID, createdData.Client.AppID, createdData.Key.ID)
	// BE-IDN-057: listing a newly created Key exposes one active secret ID.
	initialList, initialData := portalRequest(t, f, http.MethodGet, "/api/v1/portal/keys", nil)
	require.Equal(t, http.StatusOK, initialList.Code)
	initial := listedPortalSecrets(t, initialData["data"], createdData.Client.ID)
	require.Equal(t, []portalListedSecret{{ID: createdData.Key.ID, Prefix: createdData.Key.Prefix, Status: "active"}}, initial)
	t.Log("BE-IDN-057 #1: list contains one active secret with the issued ID and prefix")
	replay, receipt := portalRequest(t, f, http.MethodPost, "/api/v1/portal/keys", create, "create-key")
	require.Equal(t, http.StatusCreated, replay.Code)
	require.JSONEq(t, `{"delivered":true}`, string(receipt["data"]))
	duplicate, _ := portalRequest(t, f, http.MethodPost, "/api/v1/portal/keys", create)
	require.Equal(t, http.StatusConflict, duplicate.Code)
	clientID := createdData.Client.ID

	patchResponse, patched := portalRequest(t, f, http.MethodPatch, fmt.Sprintf("/api/v1/portal/keys/%d", clientID), map[string]any{
		"spend_limit_daily_cents": 250, "spend_limit_monthly_cents": 1000,
	})
	require.Equal(t, http.StatusOK, patchResponse.Code, patchResponse.Body.String())
	var updated portal.Key
	require.NoError(t, json.Unmarshal(patched["data"], &updated))
	require.EqualValues(t, 250, updated.SpendLimitDailyCents)
	require.EqualValues(t, 1000, updated.SpendLimitMonthlyCents)
	negativeResponse, _ := portalRequest(t, f, http.MethodPatch, fmt.Sprintf("/api/v1/portal/keys/%d", clientID), map[string]any{"spend_limit_daily_cents": -1})
	require.Equal(t, http.StatusBadRequest, negativeResponse.Code, negativeResponse.Body.String())
	t.Logf("#6 limit PATCH HTTP %d; negative limit HTTP %d", patchResponse.Code, negativeResponse.Code)

	rotationResponse, rotated := portalRequest(t, f, http.MethodPost, fmt.Sprintf("/api/v1/portal/keys/%d/secrets", clientID), nil)
	require.Equal(t, http.StatusCreated, rotationResponse.Code)
	require.Equal(t, "no-store", rotationResponse.Header().Get("Cache-Control"))
	var rotatedData struct {
		ID     int64  `json:"id"`
		Secret string `json:"secret"`
		Prefix string `json:"prefix"`
	}
	require.NoError(t, json.Unmarshal(rotated["data"], &rotatedData))
	require.NotEmpty(t, rotatedData.Secret)
	require.True(t, createdData.Key.Secret != rotatedData.Secret, "rotation must issue a different secret")

	listResponse, listed := portalRequest(t, f, http.MethodGet, "/api/v1/portal/keys", nil)
	require.Equal(t, http.StatusOK, listResponse.Code)
	require.Contains(t, string(listed["data"]), createdData.Client.AppID)
	require.False(t, bytes.Contains(listed["data"], []byte(createdData.Key.Secret)), "list leaked first secret")
	require.False(t, bytes.Contains(listed["data"], []byte(rotatedData.Secret)), "list leaked rotated secret")
	require.False(t, bytes.Contains(listed["data"], []byte(`"secret"`)), "list exposed the secret field")
	secrets := listedPortalSecrets(t, listed["data"], clientID)
	expiry := f.now.Add(24 * time.Hour)
	require.Equal(t, []portalListedSecret{
		{ID: rotatedData.ID, Prefix: rotatedData.Prefix, Status: "active"},
		{ID: createdData.Key.ID, Prefix: createdData.Key.Prefix, Status: "active", ExpiresAt: &expiry},
	}, secrets)
	t.Log("BE-IDN-057 #2: rotation lists two active secrets, newest first, with the old secret's expiry")
	for _, plain := range []string{createdData.Key.Secret, rotatedData.Secret} {
		require.False(t, bytes.Contains(listed["data"], []byte(crypto.Fingerprint([]byte(plain)))), "list leaked a secret fingerprint")
	}
	require.Equal(t, "no-store", listResponse.Header().Get("Cache-Control"))
	t.Log("BE-IDN-057 #5: list contains no plaintext or fingerprints; Cache-Control=no-store")
	doc := readPortalContract(t)
	validateOpenAPIResponse(t, doc, "/api/v1/portal/keys", "post", createResponse.Code, createResponse.Body.Bytes())
	validateOpenAPIResponse(t, doc, "/api/v1/portal/keys", "get", listResponse.Code, listResponse.Body.Bytes())
	assertPortalSecretLogs(t, f, clientID, createdData.Key.Secret, rotatedData.Secret)
	return createdData
}

func assertPortalSecretLogs(t *testing.T, f *gatewayHTTPFixture, clientID int64, issued, rotated string) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var snapshots []string
	require.NoError(t, q.Raw(`SELECT "after"::text FROM audit_log WHERE tenant_id=? AND resource_type='api_client' AND resource_id=? AND action IN ('gateway.client.create','gateway.secret.rotate') ORDER BY id`,
		f.gatewayActor().TenantID, fmt.Sprint(clientID)).Scan(&snapshots).Error)
	require.Len(t, snapshots, 2)
	for _, snapshot := range snapshots {
		var fields map[string]int64
		require.NoError(t, json.Unmarshal([]byte(snapshot), &fields))
		require.Len(t, fields, 1)
		require.Positive(t, fields["secret_id"])
	}
	require.False(t, strings.Contains(f.logs.text(), issued), "application log leaked first secret")
	require.False(t, strings.Contains(f.logs.text(), rotated), "application log leaked rotated secret")
	t.Log("#11 issuance audit records contain only secret_id and application logs contain neither secret")
}
func assertPortalBilling(t *testing.T, f *gatewayHTTPFixture, money *billing.Service, owner model.User) {
	t.Helper()
	codes, err := money.Mint(f.ctx, billing.Actor{TenantID: owner.TenantID, UserID: owner.ID}, 500, 1, nil)
	require.NoError(t, err)
	redeemResponse, redeemed := portalRequest(t, f, http.MethodPost, "/api/v1/portal/redeem", map[string]any{"code": codes[0].Code})
	require.Equal(t, http.StatusOK, redeemResponse.Code, redeemResponse.Body.String())
	require.JSONEq(t, `{"balance_cents":500}`, string(redeemed["data"]))
	repeatResponse, repeatBody := portalRequest(t, f, http.MethodPost, "/api/v1/portal/redeem", map[string]any{"code": codes[0].Code})
	require.Equal(t, http.StatusBadRequest, repeatResponse.Code, repeatResponse.Body.String())
	var repeatMessage string
	require.NoError(t, json.Unmarshal(repeatBody["message"], &repeatMessage))
	require.Equal(t, "兑换码无效", repeatMessage)
	txnResponse, txnBody := portalRequest(t, f, http.MethodGet, "/api/v1/portal/wallet/txns?page=1&page_size=20", nil)
	require.Equal(t, http.StatusOK, txnResponse.Code, txnResponse.Body.String())
	require.Contains(t, string(txnBody["data"]), "topup")
	t.Logf("#7 valid redeem HTTP %d; repeated redeem HTTP %d with unified message", redeemResponse.Code, repeatResponse.Code)
}

func createPortalPeerKey(t *testing.T, f *gatewayHTTPFixture, peer model.User) (gateway.Client, gateway.IssuedSecret) {
	t.Helper()
	client, secret, err := f.life.Create(f.ctx, gateway.Actor{TenantID: peer.TenantID, UserID: peer.ID}, "peer-key", peer.ID, nil)
	require.NoError(t, err)
	return client, secret
}

func assertPortalUsage(t *testing.T, f *gatewayHTTPFixture, owner, peer model.User, client portalIssued, foreign gateway.Client) {
	t.Helper()
	observationLog(t, f, owner.TenantID, client.Client.ID, f.route.ID, f.now.Add(-6*24*time.Hour), 200, 11, "portal-owner-call")
	observationLog(t, f, owner.TenantID, client.Client.ID, f.route.ID, f.now.Add(-8*24*time.Hour), 200, 15, "portal-old-call")
	observationLog(t, f, owner.TenantID, client.Client.ID, f.route.ID, f.now.Add(-time.Hour), 0, 0, "portal-in-flight")
	observationLog(t, f, peer.TenantID, foreign.ID, f.route.ID, f.now.Add(-time.Hour), 200, 12, "portal-peer-call")
	usageResponse, usageBody := portalRequest(t, f, http.MethodGet, "/api/v1/portal/usage", nil)
	require.Equal(t, http.StatusOK, usageResponse.Code, usageResponse.Body.String())
	require.Contains(t, string(usageBody["data"]), "portal-owner-call")
	require.NotContains(t, string(usageBody["data"]), "portal-peer-call")
	var usageData struct {
		Total int64 `json:"total"`
	}
	require.NoError(t, json.Unmarshal(usageBody["data"], &usageData))
	require.EqualValues(t, 1, usageData.Total)
	summaryResponse, summaryBody := portalRequest(t, f, http.MethodGet, "/api/v1/portal/usage/summary", nil)
	require.Equal(t, http.StatusOK, summaryResponse.Code, summaryResponse.Body.String())
	var summaryData portal.UsageSummary
	require.NoError(t, json.Unmarshal(summaryBody["data"], &summaryData))
	require.EqualValues(t, usageData.Total, summaryData.TotalCalls)
	require.Equal(t, 1.0, summaryData.SuccessRate)
	require.Equal(t, 11.0, summaryData.P95LatencyMS)
	require.EqualValues(t, 7, summaryData.CostCents)
	from := f.now.Add(-31 * 24 * time.Hour).UTC().Format(time.RFC3339)
	tooWide, _ := portalRequest(t, f, http.MethodGet, "/api/v1/portal/usage?from="+from, nil)
	require.Equal(t, http.StatusBadRequest, tooWide.Code)
	t.Logf("#8/#9 owner usage total=%d, summary total_calls=%d success_rate=%g p95_latency_ms=%g cost_cents=%d", usageData.Total, summaryData.TotalCalls, summaryData.SuccessRate, summaryData.P95LatencyMS, summaryData.CostCents)
}

func assertPortalForeignKeyAccess(t *testing.T, f *gatewayHTTPFixture, foreign gateway.Client, foreignKey gateway.IssuedSecret) {
	t.Helper()
	foreignGet, _ := portalRequest(t, f, http.MethodGet, fmt.Sprintf("/api/v1/portal/keys/%d", foreign.ID), nil)
	require.Equal(t, http.StatusNotFound, foreignGet.Code, foreignGet.Body.String())
	t.Logf("#5 GET another user's Key HTTP %d", foreignGet.Code)
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPatch, fmt.Sprintf("/api/v1/portal/keys/%d", foreign.ID), map[string]any{"status": "suspended"}},
		{http.MethodPost, fmt.Sprintf("/api/v1/portal/keys/%d/secrets", foreign.ID), nil},
		{http.MethodPost, fmt.Sprintf("/api/v1/portal/keys/%d/secrets/%d/revoke", foreign.ID, foreignKey.ID), nil},
	} {
		response, body := portalRequest(t, f, tc.method, tc.path, tc.body)
		require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
		require.JSONEq(t, "10003", string(body["code"]))
		t.Logf("#5 %s %s HTTP %d code=%s message=%s", tc.method, tc.path, response.Code, body["code"], body["message"])
	}
	list, listed := portalRequest(t, f, http.MethodGet, "/api/v1/portal/keys", nil)
	require.Equal(t, http.StatusOK, list.Code)
	require.False(t, bytes.Contains(listed["data"], []byte(foreign.AppID)), "list exposed another owner's Key")
	t.Log("BE-IDN-057 #6: another owner's Key is absent from the list; detail and mutations return 404")
}

func assertPortalHistoricalSecretRevocation(t *testing.T, f *gatewayHTTPFixture, owner model.User, client portalIssued) {
	t.Helper()
	usedAt := f.now.Add(-time.Minute)
	require.NoError(t, f.gate.Touch(f.ctx, gateway.Principal{
		TenantID: owner.TenantID, OwnerUserID: owner.ID, ClientID: client.Client.ID, AppID: client.Client.AppID, SecretID: client.Key.ID,
	}, usedAt))
	list, listed := portalRequest(t, f, http.MethodGet, "/api/v1/portal/keys", nil)
	require.Equal(t, http.StatusOK, list.Code)
	before := listedPortalSecrets(t, listed["data"], client.Client.ID)
	require.Len(t, before, 2)
	require.NotEqual(t, before[0].ID, before[1].ID)
	require.Equal(t, &usedAt, before[1].LastUsedAt)
	historyID := before[1].ID
	path := fmt.Sprintf("/api/v1/portal/keys/%d/secrets/%d/revoke", client.Client.ID, historyID)
	revoked, _ := portalRequest(t, f, http.MethodPost, path, nil)
	require.Equal(t, http.StatusNoContent, revoked.Code)
	t.Log("BE-IDN-057 #3: revoking the historical ID obtained from the list after login returns 204")

	list, listed = portalRequest(t, f, http.MethodGet, "/api/v1/portal/keys", nil)
	require.Equal(t, http.StatusOK, list.Code)
	after := listedPortalSecrets(t, listed["data"], client.Client.ID)
	before[1].Status = "revoked"
	require.Equal(t, before, after)
	t.Log("BE-IDN-057 #4: the historical row is revoked and both IDs remain in their original order")
	doc := readPortalContract(t)
	validateOpenAPIResponse(t, doc, "/api/v1/portal/keys/{id}/secrets/{sid}/revoke", "post", revoked.Code, revoked.Body.Bytes())
	validateOpenAPIResponse(t, doc, "/api/v1/portal/keys", "get", list.Code, list.Body.Bytes())

	rotationPath := fmt.Sprintf("/api/v1/portal/keys/%d/secrets", client.Client.ID)
	rotation, _ := portalRequest(t, f, http.MethodPost, rotationPath, nil)
	require.Equal(t, http.StatusCreated, rotation.Code)
	list, listed = portalRequest(t, f, http.MethodGet, "/api/v1/portal/keys", nil)
	require.Equal(t, http.StatusOK, list.Code)
	newest := listedPortalSecrets(t, listed["data"], client.Client.ID)
	require.Len(t, newest, 3)
	revoked, _ = portalRequest(t, f, http.MethodPost, fmt.Sprintf("%s/%d/revoke", rotationPath, newest[0].ID), nil)
	require.Equal(t, http.StatusNoContent, revoked.Code)
	list, listed = portalRequest(t, f, http.MethodGet, "/api/v1/portal/keys", nil)
	require.Equal(t, http.StatusOK, list.Code)
	prioritized := listedPortalSecrets(t, listed["data"], client.Client.ID)
	require.Len(t, prioritized, 3)
	require.Equal(t, [3]int64{after[0].ID, newest[0].ID, historyID}, [3]int64{prioritized[0].ID, prioritized[1].ID, prioritized[2].ID})
	t.Log("BE-IDN-057 #4: an older active row precedes a newer revoked row; revoked rows remain newest first")
}

type portalListedSecret struct {
	ID         int64      `json:"id"`
	Prefix     string     `json:"prefix"`
	Status     string     `json:"status"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

func listedPortalSecrets(t *testing.T, data json.RawMessage, clientID int64) []portalListedSecret {
	t.Helper()
	var keys []struct {
		ID      int64                `json:"id"`
		Secrets []portalListedSecret `json:"secrets"`
	}
	require.NoError(t, json.Unmarshal(data, &keys))
	for _, key := range keys {
		if key.ID == clientID {
			return key.Secrets
		}
	}
	t.Fatalf("list is missing Key %d", clientID)
	return nil
}

func assertPortalKeyLimit(t *testing.T, f *gatewayHTTPFixture, clientID int64) {
	t.Helper()
	for index := 0; index < 9; index++ {
		response, _ := portalRequest(t, f, http.MethodPost, "/api/v1/portal/keys", map[string]any{"name": fmt.Sprintf("portal-key-%d", index)})
		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	}
	limitResponse, _ := portalRequest(t, f, http.MethodPost, "/api/v1/portal/keys", map[string]any{"name": "eleventh-key"})
	require.Equal(t, http.StatusConflict, limitResponse.Code, limitResponse.Body.String())
	path := fmt.Sprintf("/api/v1/portal/keys/%d", clientID)
	suspended, _ := portalRequest(t, f, http.MethodPatch, path, map[string]any{"status": "suspended"})
	require.Equal(t, http.StatusOK, suspended.Code)
	newKey, _ := portalRequest(t, f, http.MethodPost, "/api/v1/portal/keys", map[string]any{"name": "replacement"})
	require.Equal(t, http.StatusCreated, newKey.Code)
	reactivation, _ := portalRequest(t, f, http.MethodPatch, path, map[string]any{"status": "active"})
	require.Equal(t, http.StatusConflict, reactivation.Code)
	t.Logf("#4 eleventh active Key HTTP %d", limitResponse.Code)
}

func assertPortalNoRoleAccess(t *testing.T, f *gatewayHTTPFixture, userID, tenantID int64) {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	var roleCount int64
	require.NoError(t, q.Model(&model.UserRole{}).Where("tenant_id=? AND user_id=?", tenantID, userID).Count(&roleCount).Error)
	require.Zero(t, roleCount)
	t.Log("#10 user with no roles can use account and Key endpoints")
}

func portalRequest(t *testing.T, f *gatewayHTTPFixture, method, path string, payload any, key ...string) (*httptest.ResponseRecorder, map[string]json.RawMessage) {
	t.Helper()
	var raw []byte
	if payload != nil {
		var err error
		raw, err = json.Marshal(payload)
		require.NoError(t, err)
	}
	request := httptest.NewRequest(method, path, bytes.NewReader(raw))
	request.Header.Set("Authorization", "Bearer "+f.bearer)
	request.Header.Set("Content-Type", "application/json")
	if len(key) > 0 {
		request.Header.Set("Idempotency-Key", key[0])
	}
	response := httptest.NewRecorder()
	f.handler.ServeHTTP(response, request)
	var body map[string]json.RawMessage
	if response.Code != http.StatusNoContent {
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	}
	return response, body
}
