package bootstrap

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/stretchr/testify/require"
)

func TestIntegrationManagementAndCredentialLifecycleIntegration(t *testing.T) {
	f := newIntegrationHTTPFixture(t, false)
	view, input := assertIntegrationCreateAndReveal(t, f)
	assertIntegrationUpdateIsolationAndDelete(t, f, view, input)
	assertIntegrationPermissions(t, f, view, input)
}

func assertIntegrationCreateAndReveal(t *testing.T, f *integrationHTTPFixture) (integration.View, integration.Input) {
	t.Helper()
	input := f.input("ERP", "https://1.1.1.1")
	created, envelope := f.request(t, http.MethodPost, "/integrations", input)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var view integration.View
	require.NoError(t, json.Unmarshal(envelope.Data, &view))
	assertIntegrationTimestampsMatchDatabase(t, f, created, view.ID, view.CreatedAt, view.UpdatedAt, false)
	require.True(t, view.Credentials.Configured)
	require.Equal(t, f.credential[:3]+"…"+f.credential[len(f.credential)-2:], view.Credentials.Hint)
	require.NotContains(t, created.Body.String(), f.credential)

	duplicate, _ := f.request(t, http.MethodPost, "/integrations", input)
	require.Equal(t, http.StatusConflict, duplicate.Code, duplicate.Body.String())
	list, page := f.request(t, http.MethodGet, "/integrations", nil)
	require.Equal(t, http.StatusOK, list.Code)
	require.Contains(t, string(page.Data), "ERP")
	require.NotContains(t, string(page.Data), "credentials")
	t.Logf("#1 create=%d list=%d duplicate=%d", created.Code, list.Code, duplicate.Code)

	var encrypted []byte
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	require.NoError(t, q.Raw("SELECT auth_config_enc FROM integration WHERE id=?", view.ID).Row().Scan(&encrypted))
	require.NotEmpty(t, encrypted)
	require.NotContains(t, string(encrypted), f.credential)
	plain, err := f.sealer.Open(encrypted, storedIntegrationNonce(t, f, view.ID), fmt.Sprintf("integration.auth:%d:%d", f.actor.User.TenantID, view.ID), 1)
	require.NoError(t, err)
	require.Contains(t, string(plain), f.credential)
	t.Logf("#2 SELECT encode(auth_config_enc,'hex') FROM integration WHERE id=%d -> %s", view.ID, hex.EncodeToString(encrypted))

	detail, detailBody := f.request(t, http.MethodGet, fmt.Sprintf("/integrations/%d", view.ID), nil)
	require.Equal(t, http.StatusOK, detail.Code)
	require.NotContains(t, detail.Body.String(), f.credential)
	require.Contains(t, string(detailBody.Data), view.Credentials.Hint)
	var detailView integration.View
	require.NoError(t, json.Unmarshal(detailBody.Data, &detailView))
	assertIntegrationTimestampsMatchDatabase(t, f, detail, view.ID, detailView.CreatedAt, detailView.UpdatedAt, false)
	require.True(t, detailView.Credentials.Configured)
	listView := integration.Page{}
	require.NoError(t, json.Unmarshal(page.Data, &listView))
	require.NotEmpty(t, listView.List)
	for _, item := range listView.List {
		require.False(t, item.CreatedAt.IsZero())
		require.False(t, item.UpdatedAt.IsZero())
	}
	t.Logf("#3 configured=%t hint=%s; response excludes plaintext", detailView.Credentials.Configured, detailView.Credentials.Hint)

	for revealNo := 1; revealNo <= 20; revealNo++ {
		reveal, revealed := f.request(t, http.MethodPost, fmt.Sprintf("/integrations/%d/credentials/reveal", view.ID), nil)
		require.Equal(t, http.StatusOK, reveal.Code, reveal.Body.String())
		require.Equal(t, "no-store", reveal.Header().Get("Cache-Control"))
		require.Contains(t, string(revealed.Data), f.credential)
	}
	limited, _ := f.request(t, http.MethodPost, fmt.Sprintf("/integrations/%d/credentials/reveal", view.ID), nil)
	require.Equal(t, http.StatusTooManyRequests, limited.Code)
	require.NotContains(t, limited.Body.String(), f.credential)
	assertIntegrationRevealAudit(t, f, view.ID)
	t.Logf("#5 reveal request 21 -> HTTP %d", limited.Code)
	return view, input
}

func assertIntegrationUpdateIsolationAndDelete(t *testing.T, f *integrationHTTPFixture, view integration.View, input integration.Input) {
	t.Helper()
	update := integration.UpdateInput{Name: "ERP renamed", BaseURL: input.BaseURL, TimeoutMS: 15000, RetryMax: 2, QPSLimit: 5, Status: "disabled"}
	updated, updatedBody := f.request(t, http.MethodPut, fmt.Sprintf("/integrations/%d", view.ID), update)
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	require.Contains(t, string(updatedBody.Data), "ERP renamed")
	var updatedResponse integration.View
	require.NoError(t, json.Unmarshal(updatedBody.Data, &updatedResponse))
	assertIntegrationTimestampsMatchDatabase(t, f, updated, view.ID, updatedResponse.CreatedAt, updatedResponse.UpdatedAt, true)
	updatedView, err := f.service.Get(withIntegrationTrace(f.ctx), integration.Actor{TenantID: 1, UserID: f.actor.User.ID}, view.ID)
	require.NoError(t, err)
	require.True(t, updatedView.Credentials.Configured)
	require.Equal(t, 15000, updatedView.TimeoutMS)
	require.Equal(t, 2, updatedView.RetryMax)
	require.Equal(t, 5, updatedView.QPSLimit)
	t.Logf("#6 update timeout_ms=%d retry_max=%d qps_limit=%d; credentials configured=%t", updatedView.TimeoutMS, updatedView.RetryMax, updatedView.QPSLimit, updatedView.Credentials.Configured)

	credentials, credentialBody := f.request(t, http.MethodPut, fmt.Sprintf("/integrations/%d/credentials", view.ID), integration.CredentialInput{
		Credentials: map[string]string{"token": f.credential + "-rotated"},
	})
	require.Equal(t, http.StatusOK, credentials.Code, credentials.Body.String())
	var credentialResponse integration.View
	require.NoError(t, json.Unmarshal(credentialBody.Data, &credentialResponse))
	assertIntegrationTimestampsMatchDatabase(t, f, credentials, view.ID, credentialResponse.CreatedAt, credentialResponse.UpdatedAt, true)

	newType := "basic"
	switchType, _ := f.request(t, http.MethodPut, fmt.Sprintf("/integrations/%d", view.ID), integration.UpdateInput{
		Name: "ERP renamed", BaseURL: input.BaseURL, AuthType: &newType, TimeoutMS: 15000, RetryMax: 2, QPSLimit: 5, Status: "disabled",
	})
	require.Equal(t, http.StatusBadRequest, switchType.Code)
	t.Logf("#7 auth_type change without credentials -> HTTP %d", switchType.Code)

	userInfoURL := (&url.URL{Scheme: "https", User: url.User("fixture-user"), Host: "example.com"}).String()
	for _, candidate := range []struct{ label, address string }{
		{"loopback", "http://127.0.0.1"}, {"private", "http://10.0.0.1"}, {"file-scheme", "file:///etc/passwd"}, {"userinfo", userInfoURL},
	} {
		bad, _ := f.request(t, http.MethodPost, "/integrations", f.input("invalid-"+candidate.label, candidate.address))
		require.Equal(t, http.StatusBadRequest, bad.Code, "%s: %s", candidate.label, bad.Body.String())
		t.Logf("#9 %s -> HTTP %d", candidate.label, bad.Code)
	}

	otherTenant, err := f.service.Get(withIntegrationTrace(f.ctx), integration.Actor{TenantID: 2, UserID: f.actor.User.ID}, view.ID)
	require.Error(t, err)
	require.Empty(t, otherTenant.ID)
	_, err = (&integrationStore{database: f.database}).Update(f.ctx, 2, view.ID, integration.Input{
		Name: "foreign", BaseURL: "https://1.1.1.1", AuthType: "bearer", TimeoutMS: 10000, Status: "active",
	})
	require.Error(t, err)
	require.Error(t, (&integrationStore{database: f.database}).SoftDelete(f.ctx, 2, view.ID))
	assertIntegrationCrossTenantHTTP(t, f, view.ID)

	deletion, deletionBody := f.request(t, http.MethodPost, "/integrations", integration.Input{
		Name: "delete-me", BaseURL: "https://1.1.1.1", AuthType: "none", TimeoutMS: 10000, Status: "active",
	})
	require.Equal(t, http.StatusCreated, deletion.Code)
	var deletedView integration.View
	require.NoError(t, json.Unmarshal(deletionBody.Data, &deletedView))
	removed, _ := f.request(t, http.MethodDelete, fmt.Sprintf("/integrations/%d", deletedView.ID), nil)
	require.Equal(t, http.StatusNoContent, removed.Code)
	deletedDetail, _ := f.request(t, http.MethodGet, fmt.Sprintf("/integrations/%d", deletedView.ID), nil)
	require.Equal(t, http.StatusNotFound, deletedDetail.Code)
	listed, listedBody := f.request(t, http.MethodGet, "/integrations", nil)
	require.Equal(t, http.StatusOK, listed.Code)
	require.NotContains(t, string(listedBody.Data), "delete-me")
	t.Logf("#10 delete=%d detail_after_delete=%d list_contains=false", removed.Code, deletedDetail.Code)
}

func assertIntegrationTimestampsMatchDatabase(t *testing.T, f *integrationHTTPFixture, response *httptest.ResponseRecorder, id int64, createdAt, updatedAt time.Time, requireUpdated bool) {
	t.Helper()
	var databaseCreatedAt, databaseUpdatedAt time.Time
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	require.NoError(t, q.Raw("SELECT created_at, updated_at FROM integration WHERE id=?", id).Row().Scan(&databaseCreatedAt, &databaseUpdatedAt))
	require.False(t, createdAt.IsZero())
	require.False(t, updatedAt.IsZero())
	require.WithinDuration(t, databaseCreatedAt, createdAt, time.Second)
	require.WithinDuration(t, databaseUpdatedAt, updatedAt, time.Second)
	if requireUpdated {
		require.True(t, updatedAt.After(createdAt), "updated_at must be after created_at")
	}
	t.Logf("timestamp response=%s SQL=SELECT created_at,updated_at FROM integration WHERE id=%d -> %s,%s", response.Body.String(), id,
		databaseCreatedAt.Format(time.RFC3339Nano), databaseUpdatedAt.Format(time.RFC3339Nano))
}

func assertIntegrationCrossTenantHTTP(t *testing.T, f *integrationHTTPFixture, id int64) {
	t.Helper()
	template := f.template(t, "integration-"+f.credential[:8])
	provisioned := f.provision(t, template.ID, "integration-tenant-"+f.credential[:8])
	tokens, _ := f.accept(t, provisioned, "integration-tenant-"+f.credential[:8]+"-admin")
	original := f.bearer
	f.bearer = tokens.AccessToken
	defer func() { f.bearer = original }()
	read, _ := f.request(t, http.MethodGet, fmt.Sprintf("/integrations/%d", id), nil)
	require.Equal(t, http.StatusNotFound, read.Code)
	update, _ := f.request(t, http.MethodPut, fmt.Sprintf("/integrations/%d", id), integration.UpdateInput{
		Name: "foreign", BaseURL: "https://1.1.1.1", TimeoutMS: 10000, Status: "active",
	})
	require.Equal(t, http.StatusNotFound, update.Code)
	remove, _ := f.request(t, http.MethodDelete, fmt.Sprintf("/integrations/%d", id), nil)
	require.Equal(t, http.StatusNotFound, remove.Code)
	t.Log("#11 tenant 2 GET/PUT/DELETE returned HTTP 404")
}

func assertIntegrationPermissions(t *testing.T, f *integrationHTTPFixture, view integration.View, input integration.Input) {
	t.Helper()
	if err := removeIntegrationManageAndDebug(t, f); err != nil {
		t.Fatal(err)
	}
	list, _ := f.request(t, http.MethodGet, "/integrations", nil)
	require.Equal(t, http.StatusOK, list.Code)
	for _, operation := range []struct {
		method, path string
		payload      any
	}{
		{http.MethodPost, "/integrations", input},
		{http.MethodPost, fmt.Sprintf("/integrations/%d/test", view.ID), nil},
	} {
		denied, _ := f.request(t, operation.method, operation.path, operation.payload)
		require.Equal(t, http.StatusForbidden, denied.Code)
	}
	t.Log("#12 list-only permission returned list=200, create=403, test=403")
}

func TestIntegrationConnectivityRealHTTPSIntegration(t *testing.T) {
	address := os.Getenv("INTEGRATION_HTTPS_TEST_URL")
	if address == "" {
		t.Skip("INTEGRATION_HTTPS_TEST_URL is unset")
	}
	f := newIntegrationHTTPFixture(t, false)
	input := integration.Input{Name: "HTTPS probe", BaseURL: address, AuthType: "none", TimeoutMS: 10000, Status: "active"}
	created, envelope := f.request(t, http.MethodPost, "/integrations", input)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var out integration.View
	require.NoError(t, json.Unmarshal(envelope.Data, &out))
	response, result := f.request(t, http.MethodPost, fmt.Sprintf("/integrations/%d/test", out.ID), nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var probe integration.TestResult
	require.NoError(t, json.Unmarshal(result.Data, &probe))
	require.True(t, probe.OK, response.Body.String())
	require.GreaterOrEqual(t, probe.StatusCode, 200)
	require.Less(t, probe.StatusCode, 400)
	parsed, err := url.Parse(address)
	require.NoError(t, err)
	t.Logf("#8 host=%s status_code=%d latency_ms=%d ok=%t", parsed.Hostname(), probe.StatusCode, probe.LatencyMS, probe.OK)
}

func storedIntegrationNonce(t *testing.T, f *integrationHTTPFixture, id int64) []byte {
	t.Helper()
	var nonce []byte
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	require.NoError(t, q.Raw("SELECT auth_nonce FROM integration WHERE id=?", id).Row().Scan(&nonce))
	return nonce
}

func assertIntegrationRevealAudit(t *testing.T, f *integrationHTTPFixture, id int64) {
	t.Helper()
	var count int64
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	require.NoError(t, q.Raw("SELECT count(*) FROM audit_log WHERE action='integration.credential.reveal' AND resource_id=?", fmt.Sprint(id)).Scan(&count).Error)
	require.EqualValues(t, 20, count)
	var auditRows string
	require.NoError(t, q.Raw("SELECT coalesce(string_agg(to_jsonb(a)::text, E'\\n'), '') FROM audit_log a WHERE action='integration.credential.reveal' AND resource_id=?", fmt.Sprint(id)).Scan(&auditRows).Error)
	require.NotContains(t, auditRows, f.credential)
	t.Logf("#4 reveal audit rows=%d; plaintext absent", count)
}

func removeIntegrationManageAndDebug(t *testing.T, f *integrationHTTPFixture) error {
	t.Helper()
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	if err := q.Exec("UPDATE sys_user SET is_super=false WHERE tenant_id=? AND id=?", f.actor.User.TenantID, f.actor.User.ID).Error; err != nil {
		return err
	}
	if err := q.Exec(`DELETE FROM sys_role_permission rp USING sys_user_role ur, sys_permission p
		WHERE ur.tenant_id=rp.tenant_id AND ur.role_id=rp.role_id AND p.tenant_id=rp.tenant_id
		AND p.id=rp.permission_id AND ur.tenant_id=? AND ur.user_id=? AND p.code IN (?,?)`,
		f.actor.User.TenantID, f.actor.User.ID, permission.IntegrationManage, permission.IntegrationDebug).Error; err != nil {
		return err
	}
	f.profiles.InvalidateUser(f.ctx, f.actor.User.TenantID, f.actor.User.ID)
	return nil
}
