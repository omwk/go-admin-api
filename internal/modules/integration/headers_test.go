package integration

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateHeadersRules(t *testing.T) {
	for _, header := range []string{"Host", "Content-Length", "Transfer-Encoding", "Connection", "Authorization", "Cookie", "Set-Cookie"} {
		t.Run(header, func(t *testing.T) {
			_, err := validateHeaders(map[string]string{header: "value"})
			require.Error(t, err)
			require.Contains(t, err.Error(), header)
		})
	}
	for _, headers := range []map[string]string{
		{"Bad Name": "value"},
		{"Accept": "line\nbreak"},
		{"Accept": strings.Repeat("x", 1025)},
		tooManyHeaders(),
	} {
		_, err := validateHeaders(headers)
		require.Error(t, err)
	}
	validated, err := validateHeaders(map[string]string{"accept": "json"})
	require.NoError(t, err)
	require.Equal(t, "json", validated["Accept"])
}

func tooManyHeaders() map[string]string {
	headers := make(map[string]string, 21)
	for i := 0; i < 21; i++ {
		headers["X-Test-"+http.StatusText(200)+string(rune('A'+i))] = "value"
	}
	return headers
}

func TestApplyHeadersLayering(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "https://example.test", nil)
	applyHeaders(req, map[string]string{"accept": "integration", "X-Shared": "integration"},
		map[string]string{"Accept": "endpoint", "x-shared": "endpoint"}, true)

	require.Equal(t, "endpoint", req.Header.Get("Accept"))
	require.Equal(t, "endpoint", req.Header.Get("X-Shared"))
	require.Equal(t, "application/json", req.Header.Get("Content-Type"))
	applyAuth(req, map[string]string{"token": "configured"}, "bearer")
	require.Equal(t, "Bearer configured", req.Header.Get("Authorization"))
	require.Empty(t, debugHeaders(req.Header, map[string]string{"token": "configured"}, "bearer")["Authorization"])

	empty := httptest.NewRequest(http.MethodGet, "https://example.test", nil)
	applyHeaders(empty, nil, nil, false)
	require.Empty(t, empty.Header.Get("Content-Type"))
	explicit := httptest.NewRequest(http.MethodPost, "https://example.test", nil)
	applyHeaders(explicit, map[string]string{"Content-Type": "application/custom"}, nil, true)
	require.Equal(t, "application/custom", explicit.Header.Get("Content-Type"))
}
