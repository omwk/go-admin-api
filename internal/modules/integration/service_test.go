package integration

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/audit"
	kernelcrypto "github.com/omwk/go-admin-api/internal/kernel/crypto"
	"github.com/stretchr/testify/require"
)

func TestCreateEncryptsCredentialsAndReturnsOnlyMask(t *testing.T) {
	store := &memoryStore{}
	token := randomTestSecret(t)
	sealer, err := kernelcrypto.NewKeyring(map[int][]byte{1: make([]byte, 32)}, 1)
	require.NoError(t, err)
	svc, err := NewService(store, sealer, false, time.Now)
	require.NoError(t, err)

	out, err := svc.Create(context.Background(), Actor{TenantID: 1, UserID: 2}, Input{
		Name: "ERP", BaseURL: "https://1.1.1.1", AuthType: "bearer", Credentials: map[string]string{"token": token},
	})
	require.NoError(t, err)
	require.True(t, out.Credentials.Configured)
	require.Equal(t, token[:3]+"…"+token[len(token)-2:], out.Credentials.Hint)
	require.NotContains(t, string(store.row.AuthCipher), token)
	plain, err := sealer.Open(store.row.AuthCipher, store.row.AuthNonce, "integration.auth:1:3", store.row.AuthKeyVersion)
	require.NoError(t, err)
	require.Contains(t, string(plain), token)
}

func TestConnectivityAppliesSupportedAuthentication(t *testing.T) {
	headerKey, queryKey, bearerToken := randomTestSecret(t), randomTestSecret(t), randomTestSecret(t)
	basicPassword, clientSecret, oauthAccess := randomTestSecret(t), randomTestSecret(t), randomTestSecret(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api-key":
			if r.Header.Get("X-API-Key") != headerKey {
				w.WriteHeader(http.StatusUnauthorized)
			}
		case "/query-key":
			if r.URL.Query().Get("key") != queryKey {
				w.WriteHeader(http.StatusUnauthorized)
			}
		case "/bearer":
			if r.Header.Get("Authorization") != "Bearer "+bearerToken {
				w.WriteHeader(http.StatusUnauthorized)
			}
		case "/basic":
			user, password, ok := r.BasicAuth()
			if !ok || user != "client" || password != basicPassword {
				w.WriteHeader(http.StatusUnauthorized)
			}
		case "/oauth":
			if r.Header.Get("Authorization") != "Bearer "+oauthAccess {
				w.WriteHeader(http.StatusUnauthorized)
			}
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			if _, err := fmt.Fprintf(w, `{"access_token":%q}`, oauthAccess); err != nil {
				t.Errorf("write OAuth response: %v", err)
			}
		}
	}))
	defer server.Close()

	cases := []struct {
		path, authType string
		credentials    map[string]string
	}{
		{"/api-key", "api_key", map[string]string{"location": "header", "name": "X-API-Key", "value": headerKey}},
		{"/query-key", "api_key", map[string]string{"location": "query", "name": "key", "value": queryKey}},
		{"/bearer", "bearer", map[string]string{"token": bearerToken}},
		{"/basic", "basic", map[string]string{"username": "client", "password": basicPassword}},
		{"/oauth", "oauth2_client", map[string]string{"token_url": server.URL + "/token", "client_id": "client", "client_secret": clientSecret}},
	}
	for _, tc := range cases {
		t.Run(tc.authType+tc.path, func(t *testing.T) {
			store := &memoryStore{}
			sealer, err := kernelcrypto.NewKeyring(map[int][]byte{1: make([]byte, 32)}, 1)
			require.NoError(t, err)
			svc, err := NewService(store, sealer, true, time.Now)
			require.NoError(t, err)
			out, err := svc.Create(context.Background(), Actor{TenantID: 1, UserID: 2}, Input{
				Name: tc.path, BaseURL: server.URL + tc.path, AuthType: tc.authType, Credentials: tc.credentials,
			})
			require.NoError(t, err)
			result, err := svc.Test(context.Background(), Actor{TenantID: 1, UserID: 2}, out.ID)
			require.NoError(t, err)
			require.True(t, result.OK, fmt.Sprintf("status=%d error=%s", result.StatusCode, result.Error))
		})
	}
}

func TestConnectivityMapsRejectedCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer server.Close()
	store := &memoryStore{}
	sealer, err := kernelcrypto.NewKeyring(map[int][]byte{1: make([]byte, 32)}, 1)
	require.NoError(t, err)
	svc, err := NewService(store, sealer, true, time.Now)
	require.NoError(t, err)
	out, err := svc.Create(context.Background(), Actor{TenantID: 1, UserID: 2}, Input{
		Name: "rejected", BaseURL: server.URL, AuthType: "bearer", Credentials: map[string]string{"token": randomTestSecret(t)},
	})
	require.NoError(t, err)
	result, err := svc.Test(context.Background(), Actor{TenantID: 1, UserID: 2}, out.ID)
	require.NoError(t, err)
	require.Equal(t, 401, result.StatusCode)
	require.Equal(t, "auth_failed", result.Error)
}

func randomTestSecret(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 32)
	_, err := rand.Read(raw)
	require.NoError(t, err)
	defer clear(raw)
	return hex.EncodeToString(raw)
}

func TestUpdateRejectsAuthTypeChangeWithoutCredentials(t *testing.T) {
	store := &memoryStore{row: Definition{ID: 3, TenantID: 1, Name: "ERP", BaseURL: "https://127.0.0.1", AuthType: "bearer", Status: "active"}}
	sealer, err := kernelcrypto.NewKeyring(map[int][]byte{1: make([]byte, 32)}, 1)
	require.NoError(t, err)
	svc, err := NewService(store, sealer, true, time.Now)
	require.NoError(t, err)

	newType := "basic"
	_, err = svc.Update(context.Background(), Actor{TenantID: 1, UserID: 2}, 3, UpdateInput{
		Name: "ERP", BaseURL: "http://127.0.0.1", AuthType: &newType, TimeoutMS: 10000, Status: "active",
	})
	require.Error(t, err)
}

type memoryStore struct {
	row Definition
}

func (*memoryStore) SyncPlatform(context.Context, int64, int64) error { return nil }

func (s *memoryStore) Transaction(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}
func (s *memoryStore) List(context.Context, int64, int, int) ([]Definition, int64, error) {
	return nil, 0, nil
}
func (s *memoryStore) Get(_ context.Context, tenant, id int64) (Definition, error) {
	if s.row.TenantID != tenant || s.row.ID != id {
		return Definition{}, notFound()
	}
	return s.row, nil
}
func (s *memoryStore) Lock(ctx context.Context, tenant, id int64) (Definition, error) {
	return s.Get(ctx, tenant, id)
}
func (s *memoryStore) Create(_ context.Context, row *Definition) error {
	row.ID = 3
	s.row = *row
	return nil
}
func (s *memoryStore) Update(_ context.Context, _, _ int64, in Input) (Definition, error) {
	s.row.Name = in.Name
	s.row.BaseURL = in.BaseURL
	s.row.AuthType = in.AuthType
	return s.row, nil
}
func (s *memoryStore) SetCredentials(_ context.Context, _, _ int64, authType string, cipher, nonce []byte, version int) (Definition, error) {
	s.row.AuthType, s.row.AuthCipher, s.row.AuthNonce, s.row.AuthKeyVersion = authType, cipher, nonce, version
	return s.row, nil
}
func (s *memoryStore) SoftDelete(context.Context, int64, int64) error { return nil }
func (s *memoryStore) HasActiveEndpoints(context.Context, int64, int64) (bool, error) {
	return false, nil
}
func (s *memoryStore) RecordReveal(context.Context, audit.Event, int) error { return nil }
func (s *memoryStore) Audit(context.Context, audit.Event) error             { return nil }
