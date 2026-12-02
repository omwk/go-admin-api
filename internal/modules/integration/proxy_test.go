package integration

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestProxyValuesValidatesDeclaredSourcesAndRequiredValues(t *testing.T) {
	endpoint := Endpoint{Parameters: []Parameter{
		{Name: "id", In: "path", Required: true, Type: "string"},
		{Name: "limit", In: "query", Required: true, Type: "integer"},
		{Name: "state", In: "body", Required: true, Type: "string"},
	}}
	values, message := proxyValues(endpoint, ProxyInput{
		PathValues: map[string]string{"id": "abc"},
		Query:      url.Values{"limit": {"3"}},
		Body:       map[string]any{"state": "ready"},
	})
	require.Empty(t, message)
	require.Equal(t, "abc", values["id"])
	require.Equal(t, float64(3), values["limit"])
	require.Equal(t, "ready", values["state"])

	_, message = proxyValues(endpoint, ProxyInput{Query: map[string][]string{"other": {"secret"}}})
	require.Equal(t, "参数 other 未在端点中声明", message)
	_, message = proxyValues(endpoint, ProxyInput{PathValues: map[string]string{"id": "abc"}})
	require.Equal(t, "必填参数 limit 缺失", message)
}

type proxyTestStore struct {
	Store
	EndpointRepository
	definition Definition
	endpoint   Endpoint
	logs       []CallLog
}

func (s *proxyTestStore) Get(context.Context, int64, int64) (Definition, error) {
	return s.definition, nil
}

func (s *proxyTestStore) GetEndpoint(context.Context, int64, int64, int64) (Endpoint, error) {
	return s.endpoint, nil
}

func (s *proxyTestStore) RecordCall(_ context.Context, call CallLog) error {
	s.logs = append(s.logs, call)
	return nil
}

func TestProxyCallsEndpointAndMapsUpstreamFailures(t *testing.T) {
	for _, test := range []struct {
		name     string
		status   int
		response string
		failure  string
		timeout  bool
	}{
		{name: "success", status: http.StatusOK, response: `{"ok":true}`},
		{name: "upstream error", status: http.StatusBadGateway, response: `{"error":"hidden"}`, failure: "upstream_status"},
		{name: "oversize", status: http.StatusOK, response: strings.Repeat("x", (1<<20)+1), failure: "oversize"},
		{name: "timeout", failure: "timeout", timeout: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if test.timeout {
					select {
					case <-r.Context().Done():
					case <-time.After(100 * time.Millisecond):
					}
					return
				}
				require.Equal(t, "configured", r.Header.Get("X-Integration"))
				require.Equal(t, "endpoint", r.Header.Get("X-Endpoint"))
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				var payload map[string]any
				require.NoError(t, json.Unmarshal(body, &payload))
				require.Equal(t, "private", payload["value"])
				w.WriteHeader(test.status)
				_, err = io.WriteString(w, test.response)
				require.NoError(t, err)
			}))
			defer server.Close()
			store := &proxyTestStore{
				definition: Definition{ID: 9, TenantID: 3, BaseURL: server.URL, AuthType: "none", Headers: map[string]string{"X-Integration": "configured"}, TimeoutMS: 5000, Status: "active"},
				endpoint:   Endpoint{ID: 7, IntegrationID: 9, Method: http.MethodPost, Path: "/proxy", Headers: map[string]string{"X-Endpoint": "endpoint"}, Parameters: []Parameter{{Name: "value", In: "body", Required: true, Type: "string"}}, BodyTemplate: json.RawMessage(`{"value":"{{value}}"}`), Status: "active"},
			}
			service, err := NewService(store, nil, true, time.Now)
			require.NoError(t, err)
			if test.timeout {
				store.definition.TimeoutMS = 25
			}
			result, err := service.Proxy(context.Background(), ProxyInput{TenantID: 3, IntegrationID: 9, EndpointID: 7, TraceID: "trace", Body: map[string]any{"value": "private"}})
			require.NoError(t, err)
			require.Equal(t, test.status, result.StatusCode)
			require.Equal(t, test.failure, result.Failure)
			if test.failure == "oversize" {
				require.Empty(t, result.Body)
			}
			require.Len(t, store.logs, 1)
			require.Equal(t, "trace", store.logs[0].TraceID)
			require.Equal(t, test.failure, store.logs[0].ErrorCode)
			require.Equal(t, len(test.response), store.logs[0].ResponseBytes)
		})
	}
}

func TestProxyRejectsUnsupportedOAuthClient(t *testing.T) {
	store := &proxyTestStore{definition: Definition{ID: 9, TenantID: 3, AuthType: "oauth2_client", Status: "active"}}
	service, err := NewService(store, nil, true, time.Now)
	require.NoError(t, err)
	result, err := service.Proxy(context.Background(), ProxyInput{TenantID: 3, IntegrationID: 9, EndpointID: 7})
	require.NoError(t, err)
	require.Equal(t, "unsupported_auth", result.Failure)
}
