package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	kernelcrypto "github.com/omwk/go-admin-api/internal/kernel/crypto"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/stretchr/testify/require"
)

type endpointMemoryStore struct {
	*memoryStore
	endpoint Endpoint
	call     CallLog
	filter   CallFilter
}

func (s *endpointMemoryStore) ListEndpoints(context.Context, int64, int64) ([]Endpoint, error) {
	return []Endpoint{s.endpoint}, nil
}
func (s *endpointMemoryStore) GetEndpoint(_ context.Context, tenant, integrationID, id int64) (Endpoint, error) {
	if tenant != s.endpointTenant() || integrationID != s.endpoint.IntegrationID || id != s.endpoint.ID {
		return Endpoint{}, notFound()
	}
	return s.endpoint, nil
}
func (s *endpointMemoryStore) endpointTenant() int64 { return s.row.TenantID }
func (s *endpointMemoryStore) SaveEndpoint(_ context.Context, _, _, _ int64, _ EndpointInput) (Endpoint, error) {
	return Endpoint{}, nil
}
func (s *endpointMemoryStore) DeleteEndpoint(context.Context, int64, int64, int64) error { return nil }
func (s *endpointMemoryStore) RecordCall(_ context.Context, call CallLog) error {
	s.call = call
	return nil
}
func (s *endpointMemoryStore) ListCalls(_ context.Context, filter CallFilter) (CallPage, error) {
	s.filter = filter
	return CallPage{Page: filter.Page, PageSize: filter.PageSize}, nil
}

func TestDebugRendersDeclaredValuesSendsAuthAndStoresMetadataOnly(t *testing.T) {
	apiKey := randomTestSecret(t)
	var gotPath, gotAuth, gotBody, gotAccept, gotEndpointHeader string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		gotAuth = r.Header.Get("X-API-Key")
		gotAccept = r.Header.Get("Accept")
		gotEndpointHeader = r.Header.Get("X-Endpoint")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		if _, err := w.Write([]byte(`{"ok":true}`)); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer server.Close()
	base := &memoryStore{row: Definition{ID: 7, TenantID: 1, BaseURL: server.URL, AuthType: "api_key", Status: "active", Headers: map[string]string{"Accept": "application/json", "X-API-Key": "unsafe-placeholder"}}}
	sealer, err := kernelcrypto.NewKeyring(map[int][]byte{1: make([]byte, 32)}, 1)
	require.NoError(t, err)
	cipher, nonce, version, err := sealer.Seal([]byte(`{"location":"header","name":"X-API-Key","value":"`+apiKey+`"}`), credentialAAD(1, 7))
	require.NoError(t, err)
	base.row.AuthCipher, base.row.AuthNonce, base.row.AuthKeyVersion = cipher, nonce, version
	store := &endpointMemoryStore{memoryStore: base, endpoint: Endpoint{ID: 9, IntegrationID: 7, Method: "POST", Path: "/v1/orders/{order_id}", Headers: map[string]string{"X-Endpoint": "endpoint"}, Parameters: []Parameter{{Name: "order_id", In: "path", Required: true, Type: "string"}, {Name: "page", In: "query", Type: "integer"}, {Name: "state", In: "body", Type: "string"}}, BodyTemplate: json.RawMessage(`{"state":"{{state}}","fixed":20}`)}}
	svc, err := NewService(store, sealer, true, time.Now)
	require.NoError(t, err)
	out, err := svc.Debug(context.Background(), Actor{TenantID: 1, UserID: 2}, 7, 9, DebugInput{Values: map[string]any{"order_id": "A-1", "page": float64(2), "state": "ready"}}, "trace-safe")
	require.NoError(t, err)
	require.Equal(t, "/v1/orders/A-1?page=2", gotPath)
	require.Equal(t, apiKey, gotAuth)
	require.Equal(t, "application/json", gotAccept)
	require.Equal(t, "endpoint", gotEndpointHeader)
	t.Logf("test server received Accept=%q X-Endpoint=%q and configured X-API-Key", gotAccept, gotEndpointHeader)
	require.JSONEq(t, `{"state":"ready","fixed":20}`, gotBody)
	require.JSONEq(t, `{"ok":true}`, string(mustJSON(t, out.Response)))
	require.Equal(t, "/v1/orders/A-1", out.Request.Path)
	require.Equal(t, "application/json", out.Request.Headers["Accept"])
	require.Equal(t, "endpoint", out.Request.Headers["X-Endpoint"])
	require.NotContains(t, out.Request.Headers, "Authorization")
	require.NotContains(t, out.Request.Headers, "X-API-Key")
	require.NotContains(t, string(mustJSON(t, out)), apiKey)
	require.Equal(t, "trace-safe", store.call.TraceID)
	require.Equal(t, "debug", store.call.Caller)
	callLogJSON := string(mustJSON(t, store.call))
	require.NotContains(t, callLogJSON, "request_body")
	require.NotContains(t, callLogJSON, "response_body")
	require.NotContains(t, callLogJSON, apiKey)
	t.Log("call log metadata inspected: payload fields and credential are absent")
}

func TestDebugRejectsUnknownValuesOAuthAndUnsafeDestination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write([]byte(strings.Repeat("x", 65*1024))); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		name     string
		row      Definition
		values   map[string]any
		wantCode int
	}{{"unknown", Definition{ID: 1, TenantID: 1, BaseURL: server.URL, AuthType: "none"}, map[string]any{"other": "x"}, 400}, {"oauth", Definition{ID: 1, TenantID: 1, BaseURL: server.URL, AuthType: "oauth2_client"}, nil, 422}, {"unsafe", Definition{ID: 1, TenantID: 1, BaseURL: "http://10.0.0.1", AuthType: "none"}, nil, 400}} {
		t.Run(tc.name, func(t *testing.T) {
			store := &endpointMemoryStore{memoryStore: &memoryStore{row: tc.row}, endpoint: Endpoint{ID: 2, IntegrationID: 1, Method: "GET", Path: "/probe", Parameters: []Parameter{{Name: "known", In: "query", Type: "string"}}}}
			svc, err := NewService(store, nil, false, time.Now)
			require.NoError(t, err)
			_, err = svc.Debug(context.Background(), Actor{TenantID: 1, UserID: 3}, 1, 2, DebugInput{Values: tc.values}, "")
			var app *errs.AppError
			require.True(t, errors.As(err, &app))
			require.Equal(t, tc.wantCode, app.HTTPStatus)
		})
	}
	store := &endpointMemoryStore{memoryStore: &memoryStore{row: Definition{ID: 1, TenantID: 1, BaseURL: server.URL, AuthType: "none"}}, endpoint: Endpoint{ID: 2, IntegrationID: 1, Method: "GET", Path: "/probe"}}
	svc, err := NewService(store, nil, true, time.Now)
	require.NoError(t, err)
	out, err := svc.Debug(context.Background(), Actor{TenantID: 1, UserID: 3}, 1, 2, DebugInput{}, "")
	require.NoError(t, err)
	require.True(t, out.Truncated)
	require.Len(t, out.ResponseText, 64*1024)
}

func TestRenderEndpointEscapesPathAndEncodesQuery(t *testing.T) {
	e := Endpoint{Path: "/orders/{id}", Parameters: []Parameter{{Name: "id", In: "path", Required: true, Type: "string"}, {Name: "q", In: "query", Type: "string"}}}
	rendered, _, err := renderEndpoint(e, map[string]any{"id": "../ a", "q": "a & b"})
	require.NoError(t, err)
	require.Equal(t, "/orders/..%2F%20a?q=a+%26+b", rendered)
}

func TestDeclaredValuesRejectsMissingRequiredAndInvalidTypes(t *testing.T) {
	endpoint := Endpoint{Parameters: []Parameter{{Name: "id", In: "path", Required: true, Type: "string"}, {Name: "page", In: "query", Type: "integer"}}}
	_, err := declaredValues(endpoint, map[string]any{"page": float64(2)})
	require.Error(t, err)
	_, err = declaredValues(endpoint, map[string]any{"id": "42", "page": "two"})
	require.Error(t, err)
}

func TestDebugSendsBearerAndBasicAuthentication(t *testing.T) {
	for _, kind := range []string{"bearer", "basic"} {
		secret := randomTestSecret(t)
		credentials := map[string]string{"token": secret}
		if kind == "basic" {
			credentials = map[string]string{"username": "debug-user", "password": secret}
		}
		received := false
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if kind == "bearer" {
				received = r.Header.Get("Authorization") == "Bearer "+secret
			} else {
				user, password, ok := r.BasicAuth()
				received = ok && user == "debug-user" && password == secret
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		base := &memoryStore{row: Definition{ID: 1, TenantID: 1, BaseURL: server.URL, AuthType: kind, Status: "active"}}
		sealer, err := kernelcrypto.NewKeyring(map[int][]byte{1: make([]byte, 32)}, 1)
		if err != nil {
			server.Close()
			require.NoError(t, err)
		}
		plain, err := json.Marshal(credentials)
		require.NoError(t, err)
		cipher, nonce, version, err := sealer.Seal(plain, credentialAAD(1, 1))
		require.NoError(t, err)
		clear(plain)
		base.row.AuthCipher, base.row.AuthNonce, base.row.AuthKeyVersion = cipher, nonce, version
		store := &endpointMemoryStore{memoryStore: base, endpoint: Endpoint{ID: 2, IntegrationID: 1, Method: "GET", Path: "/probe"}}
		svc, err := NewService(store, sealer, true, time.Now)
		require.NoError(t, err)
		_, err = svc.Debug(context.Background(), Actor{TenantID: 1, UserID: 3}, 1, 2, DebugInput{}, "")
		require.NoError(t, err)
		require.True(t, received, kind+" authentication was received")
		server.Close()
	}
	t.Log("test servers validated configured bearer and basic authentication")
}

func TestCallLogFiltersDefaultAndMaximumRange(t *testing.T) {
	store := &endpointMemoryStore{memoryStore: &memoryStore{}}
	now := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	svc, err := NewService(store, nil, false, func() time.Time { return now })
	require.NoError(t, err)
	page, err := svc.ListCalls(context.Background(), Actor{TenantID: 1, UserID: 2}, CallFilter{})
	require.NoError(t, err)
	require.Equal(t, 1, page.Page)
	require.Equal(t, 20, page.PageSize)
	require.Equal(t, now.Add(-24*time.Hour), store.filter.From)
	require.Equal(t, now, store.filter.To)
	_, err = svc.ListCalls(context.Background(), Actor{TenantID: 1, UserID: 2}, CallFilter{From: now.Add(-31 * 24 * time.Hour), To: now})
	var app *errs.AppError
	require.ErrorAs(t, err, &app)
	require.Equal(t, 400, app.HTTPStatus)
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}
