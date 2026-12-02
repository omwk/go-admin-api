package integration

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/netguard"
)

// Proxy performs one bounded call using the stored integration credentials.
func (s *Service) Proxy(ctx context.Context, input ProxyInput) (ProxyResult, error) {
	started := s.now()
	row, err := s.store.Get(ctx, input.TenantID, input.IntegrationID)
	if err != nil {
		return ProxyResult{}, err
	}
	if row.Status != "active" {
		return ProxyResult{}, ErrUnavailable()
	}
	if row.AuthType == "oauth2_client" {
		return ProxyResult{Failure: "unsupported_auth"}, nil
	}
	repo, ok := s.store.(EndpointRepository)
	if !ok {
		return ProxyResult{}, ErrUnavailable()
	}
	endpoint, err := repo.GetEndpoint(ctx, input.TenantID, input.IntegrationID, input.EndpointID)
	if err != nil {
		return ProxyResult{}, err
	}
	if endpoint.Status != "active" {
		return ProxyResult{}, ErrUnavailable()
	}
	values, message := proxyValues(endpoint, input)
	if message != "" {
		return ProxyResult{Failure: "invalid_parameter", Message: message}, nil
	}
	rendered, body, err := renderEndpoint(endpoint, values)
	if err != nil {
		return ProxyResult{Failure: "invalid_parameter", Message: "请求参数无效"}, nil
	}
	full := strings.TrimRight(row.BaseURL, "/") + rendered
	target, err := netguard.Validate(ctx, full, s.allowLocal)
	if err != nil {
		return s.recordProxy(ctx, input, ProxyResult{Failure: "network"}, len(body), 0, err, started)
	}
	credentials, err := s.openCredentials(row)
	if err != nil {
		return ProxyResult{}, err
	}
	timeout := time.Duration(row.TimeoutMS) * time.Millisecond
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := debugClient(target.Scheme, s.allowLocal, timeout)
	defer client.CloseIdleConnections()
	request, err := http.NewRequestWithContext(callCtx, endpoint.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		return ProxyResult{Failure: "network"}, nil
	}
	applyHeaders(request, row.Headers, endpoint.Headers, len(body) > 0)
	applyAuth(request, credentials, row.AuthType)
	response, callErr := client.Do(request)
	if callErr != nil {
		failure := "network"
		if callCtx.Err() != nil || strings.Contains(strings.ToLower(callErr.Error()), "timeout") {
			failure = "timeout"
		}
		return s.recordProxy(ctx, input, ProxyResult{Failure: failure, RequestBytes: len(body)}, len(body), 0, callErr, started)
	}
	defer response.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if readErr != nil {
		return s.recordProxy(ctx, input, ProxyResult{Failure: "network", RequestBytes: len(body)}, len(body), len(raw), readErr, started)
	}
	result := ProxyResult{StatusCode: response.StatusCode, Body: raw, RequestBytes: len(body)}
	if len(raw) > 1<<20 {
		result.Body, result.Failure = nil, "oversize"
	} else if response.StatusCode < 200 || response.StatusCode >= 300 {
		result.Failure = "upstream_status"
	}
	return s.recordProxy(ctx, input, result, len(body), len(raw), nil, started)
}

func proxyValues(endpoint Endpoint, input ProxyInput) (map[string]any, string) {
	values := make(map[string]any, len(input.PathValues)+len(input.Query)+len(input.Body))
	for _, parameter := range endpoint.Parameters {
		switch parameter.In {
		case "path":
			if value, ok := input.PathValues[parameter.Name]; ok {
				parsed, valid := queryValue(parameter.Type, value)
				if !valid {
					return nil, "参数 " + parameter.Name + " 无效"
				}
				values[parameter.Name] = parsed
			}
		case "query":
			if entries, ok := input.Query[parameter.Name]; ok {
				if len(entries) != 1 {
					return nil, "参数 " + parameter.Name + " 无效"
				}
				value, ok := queryValue(parameter.Type, entries[0])
				if !ok {
					return nil, "参数 " + parameter.Name + " 无效"
				}
				values[parameter.Name] = value
			}
		case "body":
			if value, ok := input.Body[parameter.Name]; ok {
				values[parameter.Name] = value
			}
		default:
			return nil, "端点参数声明无效"
		}
	}
	declared := map[string]struct{}{}
	for _, parameter := range endpoint.Parameters {
		declared[parameter.Name] = struct{}{}
	}
	for name := range input.Query {
		if _, ok := declared[name]; !ok || !parameterIn(endpoint, name, "query") {
			return nil, "参数 " + name + " 未在端点中声明"
		}
	}
	for name := range input.Body {
		if _, ok := declared[name]; !ok || !parameterIn(endpoint, name, "body") {
			return nil, "参数 " + name + " 未在端点中声明"
		}
	}
	for _, parameter := range endpoint.Parameters {
		if parameter.Required {
			if _, ok := values[parameter.Name]; !ok {
				return nil, "必填参数 " + parameter.Name + " 缺失"
			}
		}
	}
	if _, err := declaredValues(endpoint, values); err != nil {
		return nil, "请求参数无效"
	}
	return values, ""
}

func parameterIn(endpoint Endpoint, name, source string) bool {
	for _, parameter := range endpoint.Parameters {
		if parameter.Name == name && parameter.In == source {
			return true
		}
	}
	return false
}

func queryValue(kind, value string) (any, bool) {
	switch kind {
	case "string":
		return value, true
	case "boolean":
		parsed, err := strconv.ParseBool(value)
		return parsed, err == nil
	case "number", "integer":
		parsed, err := strconv.ParseFloat(value, 64)
		return parsed, err == nil && (kind != "integer" || parsed == float64(int64(parsed)))
	default:
		return nil, false
	}
}

func (s *Service) recordProxy(ctx context.Context, input ProxyInput, result ProxyResult, requestBytes, responseBytes int, callErr error, started ...time.Time) (ProxyResult, error) {
	if repo, ok := s.store.(EndpointRepository); ok {
		now := s.now()
		latency := 0
		if len(started) > 0 {
			latency = int(now.Sub(started[0]).Milliseconds())
		}
		log := CallLog{TenantID: input.TenantID, IntegrationID: input.IntegrationID, EndpointID: input.EndpointID, Caller: "gateway", StatusCode: result.StatusCode, LatencyMS: latency, RequestBytes: requestBytes, ResponseBytes: responseBytes, TraceID: input.TraceID, CalledAt: now}
		if result.Failure != "" {
			log.ErrorCode = result.Failure
		}
		if callErr != nil {
			log.ErrorCode = result.Failure
		}
		if err := repo.RecordCall(ctx, log); err != nil {
			return ProxyResult{}, err
		}
	}
	return result, nil
}
