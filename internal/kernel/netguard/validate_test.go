package netguard

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateRequiresPublicHTTPS(t *testing.T) {
	for _, raw := range []string{
		"http://example.com",
		"file:///etc/passwd",
		"https://user:pass@example.com",
		"https://example.com/path#fragment",
		"https://127.0.0.1",
		"https://10.0.0.1",
		"https://169.254.169.254",
	} {
		t.Run(raw, func(t *testing.T) {
			_, err := Validate(context.Background(), raw, false)
			require.Error(t, err)
		})
	}
}

func TestValidateAllowsLoopbackHTTPOnlyWhenEnabled(t *testing.T) {
	u, err := Validate(context.Background(), "http://127.0.0.1:8080/health", true)
	require.NoError(t, err)
	require.Equal(t, "http", u.Scheme)
	require.Equal(t, "127.0.0.1", u.Hostname())
	u, err = Validate(context.Background(), "http://localhost:8080/health", true)
	require.NoError(t, err)
	require.Equal(t, "localhost", u.Hostname())

	_, err = Validate(context.Background(), "http://10.0.0.1", true)
	require.Error(t, err)
	_, err = Validate(context.Background(), "http://example.com", true)
	require.Error(t, err)
}
