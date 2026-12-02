package bootstrap

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	kernelcrypto "github.com/omwk/go-admin-api/internal/kernel/crypto"
	"github.com/omwk/go-admin-api/internal/kernel/logger"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/stretchr/testify/require"
)

type integrationHTTPFixture struct {
	*tenantFixture
	service    *integration.Service
	sealer     kernelcrypto.Sealer
	profiles   *identity.ProfileService
	credential string
}

func newIntegrationHTTPFixture(t *testing.T, allowLocal bool) *integrationHTTPFixture {
	t.Helper()
	f := &integrationHTTPFixture{tenantFixture: newTenantFixture(t)}
	sealer, err := kernelcrypto.NewKeyring(map[int][]byte{1: shopRandomBytes(t, 32)}, 1)
	require.NoError(t, err)
	f.sealer = sealer
	f.credential = hex.EncodeToString(shopRandomBytes(t, 32))
	f.service, err = integration.NewService(&integrationStore{database: f.database}, sealer, allowLocal, time.Now)
	require.NoError(t, err)
	f.profiles = f.tenantFixture.profiles
	require.NoError(t, integration.RegisterAdminRoutes(f.router, f.identityFixture.service, f.profiles, f.service))
	return f
}

func (f *integrationHTTPFixture) request(t *testing.T, method, path string, payload any) (*httptest.ResponseRecorder, adminEnvelope) {
	t.Helper()
	var body []byte
	if payload != nil {
		var err error
		body, err = json.Marshal(payload)
		require.NoError(t, err)
	}
	return integrationRequestRaw(t, f.router, f.bearer, method, path, body)
}

func integrationRequestRaw(t *testing.T, router http.Handler, bearer, method, path string, body []byte) (*httptest.ResponseRecorder, adminEnvelope) {
	t.Helper()
	request := httptest.NewRequest(method, "/api/v1/admin"+path, bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+bearer)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	var envelope adminEnvelope
	if response.Code != http.StatusNoContent {
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &envelope))
	}
	return response, envelope
}

func (f *integrationHTTPFixture) input(name, baseURL string) integration.Input {
	return integration.Input{Name: name, BaseURL: baseURL, AuthType: "bearer", Credentials: map[string]string{"token": f.credential},
		TimeoutMS: 10000, RetryMax: 0, QPSLimit: 0, Status: "active"}
}

func withIntegrationTrace(ctx context.Context) context.Context {
	return logger.WithTraceID(ctx, "integration-http-test")
}
