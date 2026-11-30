package connector

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type testPlatform struct{ code string }

func (p testPlatform) Code() string             { return p.code }
func (testPlatform) Capabilities() Capabilities { return Capabilities{} }
func (testPlatform) Fetch(context.Context, Credential, FetchRequest) (FetchResult, error) {
	return FetchResult{}, nil
}

func TestRegistryRejectsDuplicatesAndSortsCodes(t *testing.T) {
	registry := NewRegistry()
	require.Error(t, registry.Register(nil))
	require.NoError(t, registry.Register(testPlatform{code: "z"}))
	require.NoError(t, registry.Register(testPlatform{code: "a"}))
	require.Error(t, registry.Register(testPlatform{code: "a"}))
	require.Equal(t, []string{"a", "z"}, registry.List())
}

func TestPlatformErrorPreservesKindAndStatus(t *testing.T) {
	err := &PlatformError{Kind: ErrRateLimited, Status: 429, RetryAfterSeconds: 60}
	require.Equal(t, ErrRateLimited, err.Kind)
	require.Equal(t, 429, err.Status)
	require.Contains(t, err.Error(), "rate_limited")
}

type testResolver func(context.Context, string) (Platform, bool, error)

func (r testResolver) Resolve(ctx context.Context, code string) (Platform, bool, error) {
	return r(ctx, code)
}

func TestRegistryResolveKeepsStaticLookupFirst(t *testing.T) {
	registry := NewRegistry()
	require.NoError(t, registry.Register(testPlatform{code: "static"}))
	ctx := context.Background()
	resolverError := errors.New("resolver unavailable")
	registry.WithResolver(testResolver(func(gotCtx context.Context, code string) (Platform, bool, error) {
		require.Equal(t, ctx, gotCtx)
		require.Equal(t, "dynamic", code)
		return nil, false, resolverError
	}))
	platform, found, err := registry.Resolve(ctx, "static")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "static", platform.Code())
	_, found = registry.Get("dynamic")
	require.False(t, found)
	_, found, err = registry.Resolve(ctx, "dynamic")
	require.False(t, found)
	require.ErrorIs(t, err, resolverError)
}
