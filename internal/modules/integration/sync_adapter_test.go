package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/omwk/go-admin-api/internal/kernel/crypto"
	"github.com/omwk/go-admin-api/internal/kernel/logger"
	"github.com/omwk/go-admin-api/internal/modules/connector"
	"github.com/stretchr/testify/require"
)

func testSyncAdapter(endpoint Endpoint, baseURL string, allowLocal bool) *SyncAdapter {
	endpoint.Resource = string(connector.ResourceOrder)
	if endpoint.Method == "" {
		endpoint.Method = http.MethodGet
	}
	if endpoint.Path == "" {
		endpoint.Path = "/orders"
	}
	return &SyncAdapter{service: &Service{allowLocal: allowLocal}, endpoints: []Endpoint{endpoint},
		definition: Definition{ID: 7, TenantID: 1, Status: "active", AuthType: "none", TimeoutMS: 1000, BaseURL: baseURL}}
}

func TestSyncAdapterPagination(t *testing.T) {
	for _, tc := range []struct{ mode, key, first, next, second string }{
		{"cursor", "cursor", "", "cursor-2", "cursor-2"},
		{"offset", "page", "1", "1", "2"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			requests := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.URL.RequestURI()
				switch r.URL.Query().Get(tc.key) {
				case tc.first:
					_, err := fmt.Fprintf(w, `{"result":{"orders":[{"key":{"id":1}},{"key":{"id":"two"}},{"key":{"id":3}}],"next":%q}}`, tc.next)
					if err != nil {
						t.Error("failed to write first page")
					}
				case tc.second:
					_, err := fmt.Fprint(w, `{"result":{"orders":[{"key":{"id":4}}]}}`)
					if err != nil {
						t.Error("failed to write second page")
					}
				default:
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			adapter := testSyncAdapter(Endpoint{PaginationMode: tc.mode, CursorPath: "result.next", ItemsPath: "result.orders",
				ExternalIDPath: "key.id", Parameters: []Parameter{{Name: "page_size", In: "query", Type: "integer"}}}, server.URL+"/api%2F", true)
			input := connector.FetchRequest{Resource: connector.ResourceOrder, PageSize: 3}
			first, err := adapter.Fetch(context.Background(), connector.Credential{}, input)
			require.NoError(t, err)
			require.True(t, first.HasMore)
			require.Equal(t, tc.next, first.NextCursor)
			require.Len(t, first.Items, 3)
			require.Equal(t, []string{"1", "two", "3"}, []string{first.Items[0].ExternalID, first.Items[1].ExternalID, first.Items[2].ExternalID})
			require.Equal(t, json.RawMessage(`{"key":{"id":"two"}}`), first.Items[1].Payload)
			input.Cursor = first.NextCursor
			last, err := adapter.Fetch(context.Background(), connector.Credential{}, input)
			require.NoError(t, err)
			require.False(t, last.HasMore)
			require.Empty(t, last.NextCursor)
			require.Len(t, last.Items, 1)
			require.Equal(t, "4", last.Items[0].ExternalID)
			for i, count := range []int{len(first.Items), len(last.Items)} {
				expected := []string{tc.first, tc.second}[i]
				require.Equal(t, "/api%2F/orders?"+tc.key+"="+expected+"&page_size=3", <-requests)
				t.Logf("GET http://[upstream]/api%%2F/orders?%s=[redacted]&page_size=[redacted] → items=%d", tc.key, count)
			}
		})
	}
}

func TestSyncAdapterEmptyAndMalformedItems(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		items      int
		more       bool
		skipped    bool
	}{
		{"empty", `{"data":[],"next":"cursor"}`, 0, false, false},
		{"one missing ID", `{"data":[{"id":1},{"other":"record"}],"next":3}`, 1, true, true},
		{"all missing IDs", `{"data":[{"other":"record"}],"next":4}`, 0, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			ctx := logger.With(context.Background(), slog.New(slog.NewTextHandler(&logs, nil)))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Has("page_size") {
					t.Error("sent undeclared page size")
				}
				if _, err := fmt.Fprint(w, tc.body); err != nil {
					t.Error("failed to write response")
				}
			}))
			defer server.Close()
			adapter := testSyncAdapter(Endpoint{PaginationMode: "cursor", CursorPath: "next", ExternalIDPath: "id"}, server.URL, true)
			result, err := adapter.Fetch(ctx, connector.Credential{}, connector.FetchRequest{Resource: connector.ResourceOrder, PageSize: 3})
			require.NoError(t, err)
			require.Len(t, result.Items, tc.items)
			require.Equal(t, tc.more, result.HasMore)
			if tc.skipped {
				require.Contains(t, logs.String(), "skipped 1 items without external IDs")
				require.Contains(t, logs.String(), "status=structure")
				require.NotContains(t, logs.String(), tc.body)
			}
		})
	}
}

func TestSyncAdapterAuthAndRedactedErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		kind   connector.ErrKind
		after  int
	}{
		{401, connector.ErrAuthExpired, 0}, {403, connector.ErrAuthExpired, 0},
		{429, connector.ErrRateLimited, 7}, {500, connector.ErrUpstream, 0}, {400, connector.ErrInvalidRequest, 0},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			token, cursor := randomTestSecret(t), randomTestSecret(t)
			var called atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called.Add(1)
				if r.Header.Get("Authorization") != "Bearer "+token || r.URL.Query().Get("after") != cursor {
					t.Error("missing configured authentication or cursor")
				}
				w.Header().Set("Retry-After", "7")
				w.WriteHeader(tc.status)
			}))
			defer server.Close()
			adapter := testSyncAdapter(Endpoint{PaginationMode: "cursor", OffsetParam: "after"}, server.URL, true)
			sealer, err := crypto.NewKeyring(map[int][]byte{1: make([]byte, 32)}, 1)
			require.NoError(t, err)
			adapter.service.sealer = sealer
			adapter.definition.AuthType = "bearer"
			input := connector.FetchRequest{Resource: connector.ResourceOrder, Cursor: cursor}
			_, err = adapter.Fetch(context.Background(), connector.Credential{}, input)
			require.Equal(t, connector.ErrAuthExpired, syncErrorKind(t, err).Kind)
			require.Zero(t, called.Load())
			row := &adapter.definition
			raw, err := json.Marshal(map[string]string{"token": token})
			require.NoError(t, err)
			row.AuthCipher, row.AuthNonce, row.AuthKeyVersion, err = sealer.Seal(raw, credentialAAD(row.TenantID, row.ID))
			clear(raw)
			require.NoError(t, err)
			_, err = adapter.Fetch(context.Background(), connector.Credential{}, input)
			failure := syncErrorKind(t, err)
			require.Equal(t, tc.kind, failure.Kind)
			require.Equal(t, tc.status, failure.Status)
			require.Equal(t, tc.after, failure.RetryAfterSeconds)
			require.Nil(t, failure.Cause)
			require.NotContains(t, err.Error(), token)
			require.NotContains(t, err.Error(), cursor)
			require.EqualValues(t, 1, called.Load())
			t.Logf("HTTP %d → %s, Retry-After=%d", tc.status, failure.Kind, failure.RetryAfterSeconds)
		})
	}
}

func TestSyncAdapterRejectsPrivateDestinationBeforeConnecting(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.StartTLS()
	defer server.Close()
	adapter := testSyncAdapter(Endpoint{}, server.URL, true)
	_, err := adapter.Fetch(context.Background(), connector.Credential{}, connector.FetchRequest{Resource: connector.ResourceOrder})
	require.Equal(t, connector.ErrUpstream, syncErrorKind(t, err).Kind)
	require.Zero(t, connections.Load())
	t.Log("loopback HTTPS rejected before dialing")
}

func syncErrorKind(t *testing.T, err error) *connector.PlatformError {
	t.Helper()
	var failure *connector.PlatformError
	require.ErrorAs(t, err, &failure)
	return failure
}
