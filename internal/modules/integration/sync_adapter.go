package integration

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/kernel/logger"
	"github.com/omwk/go-admin-api/internal/kernel/netguard"
	"github.com/omwk/go-admin-api/internal/kernel/scope"
	"github.com/omwk/go-admin-api/internal/modules/connector"
)

const maxSyncResponse = 4 << 20

// PlatformCode returns the platform identifier for a persisted integration.
func PlatformCode(id int64) string { return connector.IntegrationPrefix + strconv.FormatInt(id, 10) }

// SyncEndpointReader loads the enabled endpoint configurations for an integration.
type SyncEndpointReader interface {
	SyncEndpoints(context.Context, int64, int64) ([]Endpoint, error)
}

// Resolve builds a fresh adapter using the verified tenant of the worker.
func (s *Service) Resolve(ctx context.Context, code string) (connector.Platform, bool, error) {
	rawID, ok := strings.CutPrefix(code, connector.IntegrationPrefix)
	if !ok {
		return nil, false, nil
	}
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || id <= 0 || code != PlatformCode(id) {
		return nil, false, nil
	}
	access, err := scope.WorkFrom(ctx)
	if err != nil {
		return nil, false, nil
	}
	row, err := s.store.Get(ctx, access.TenantID(), id)
	var app *errs.AppError
	if errors.As(err, &app) && app.Code == errs.ErrNotFound {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if row.Status != "active" {
		return nil, false, nil
	}
	reader, ok := s.store.(SyncEndpointReader)
	if !ok {
		return nil, false, unavailable()
	}
	endpoints, err := reader.SyncEndpoints(ctx, row.TenantID, row.ID)
	if err != nil {
		return nil, false, err
	}
	return &SyncAdapter{service: s, definition: row, endpoints: endpoints}, true, nil
}

// SyncAdapter reads configured integration endpoints as platform pages.
type SyncAdapter struct {
	service    *Service
	definition Definition
	endpoints  []Endpoint
}

// Code returns the adapter's integration platform code.
func (a *SyncAdapter) Code() string { return PlatformCode(a.definition.ID) }

// Capabilities lists enabled resources for this integration.
func (a *SyncAdapter) Capabilities() connector.Capabilities {
	result := connector.Capabilities{Resources: make([]connector.ResourceType, 0, len(a.endpoints)), IncrementalModes: []string{"page"}}
	for _, endpoint := range a.endpoints {
		result.Resources = append(result.Resources, connector.ResourceType(endpoint.Resource))
	}
	return result
}

// Fetch retrieves one page with credentials from the integration definition.
func (a *SyncAdapter) Fetch(ctx context.Context, _ connector.Credential, input connector.FetchRequest) (connector.FetchResult, error) {
	for _, endpoint := range a.endpoints {
		if endpoint.Resource == string(input.Resource) {
			return a.fetchPage(ctx, endpoint, input)
		}
	}
	return connector.FetchResult{}, syncFailure(connector.ErrInvalidRequest)
}

func (a *SyncAdapter) fetchPage(ctx context.Context, endpoint Endpoint, input connector.FetchRequest) (connector.FetchResult, error) {
	timeout := time.Duration(a.definition.TimeoutMS) * time.Millisecond
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	started := time.Now()
	req, err := a.request(ctx, endpoint, input)
	if err != nil {
		return connector.FetchResult{}, err
	}
	client := debugClient(req.URL.Scheme, a.service.allowLocal, timeout)
	defer client.CloseIdleConnections()
	response, err := client.Do(req)
	if err != nil {
		return connector.FetchResult{}, syncFailure(connector.ErrUpstream)
	}
	defer response.Body.Close()
	if err := syncHTTPFailure(response, time.Now()); err != nil {
		return connector.FetchResult{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxSyncResponse+1))
	if err != nil || len(raw) > maxSyncResponse {
		return connector.FetchResult{}, syncFailure(connector.ErrUpstream)
	}
	result, skipped, err := parseSyncPage(endpoint, raw)
	if skipped > 0 {
		logger.From(ctx).WarnContext(ctx, fmt.Sprintf("integration response skipped %d items without external IDs", skipped),
			"integration_id", a.definition.ID, "endpoint", endpoint.ID, "status", "structure", "latency", time.Since(started))
	}
	return result, err
}

func (a *SyncAdapter) request(ctx context.Context, endpoint Endpoint, input connector.FetchRequest) (*http.Request, error) {
	target, err := netguard.Validate(ctx, a.definition.BaseURL, a.service.allowLocal)
	if err != nil {
		return nil, syncFailure(connector.ErrUpstream)
	}
	body, err := renderSyncRequest(target, endpoint, input)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, endpoint.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, syncFailure(connector.ErrInvalidRequest)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if err := a.authenticate(req); err != nil {
		return nil, err
	}
	return req, nil
}

func (a *SyncAdapter) authenticate(req *http.Request) error {
	kind := a.definition.AuthType
	if kind == "none" {
		return nil
	}
	if kind != "api_key" && kind != "bearer" && kind != "basic" {
		return syncFailure(connector.ErrInvalidRequest)
	}
	values, err := a.service.openCredentials(a.definition)
	if err != nil {
		return syncFailure(connector.ErrUpstream)
	}
	values, err = validateCredentials(req.Context(), kind, values, a.service.allowLocal)
	if err != nil {
		return syncFailure(connector.ErrAuthExpired)
	}
	applyAuth(req, values, kind)
	return nil
}

func syncFailure(kind connector.ErrKind) *connector.PlatformError {
	return &connector.PlatformError{Kind: kind}
}

func syncHTTPFailure(response *http.Response, now time.Time) error {
	status := response.StatusCode
	var kind connector.ErrKind
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		kind = connector.ErrAuthExpired
	case status == http.StatusTooManyRequests:
		kind = connector.ErrRateLimited
	case status >= 500:
		kind = connector.ErrUpstream
	default:
		kind = connector.ErrInvalidRequest
	}
	failure := &connector.PlatformError{Kind: kind, Status: status}
	if kind == connector.ErrRateLimited {
		failure.RetryAfterSeconds = syncRetryAfter(response.Header.Get("Retry-After"), now)
	}
	return failure
}

func syncRetryAfter(raw string, now time.Time) int {
	// Keep the duration conversion in the engine within time.Duration's range.
	const maxSeconds = int64(1<<63-1) / int64(time.Second)
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil {
		return int(min(maxSeconds, max(0, seconds)))
	}
	if retry, err := http.ParseTime(raw); err == nil {
		return int(max(0, retry.Sub(now)/time.Second))
	}
	return 0
}

var _ connector.Platform = (*SyncAdapter)(nil)
var _ connector.Resolver = (*Service)(nil)
