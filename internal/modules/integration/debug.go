package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/audit"
	"github.com/omwk/go-admin-api/internal/kernel/netguard"
)

func (s *Service) Debug(ctx context.Context, actor Actor, id, eid int64, input DebugInput, traceID string) (DebugResult, error) {
	row, err := s.get(ctx, actor, id)
	if err != nil {
		return DebugResult{}, err
	}
	endpoint, err := s.GetEndpoint(ctx, actor, id, eid)
	if err != nil {
		return DebugResult{}, err
	}
	if row.AuthType == "oauth2_client" {
		return DebugResult{}, ErrOAuthDebugUnsupported()
	}
	values, err := declaredValues(endpoint, input.Values)
	if err != nil {
		return DebugResult{}, err
	}
	rendered, body, err := renderEndpoint(endpoint, values)
	if err != nil {
		return DebugResult{}, err
	}
	full := strings.TrimRight(row.BaseURL, "/") + rendered
	target, err := netguard.Validate(ctx, full, s.allowLocal)
	if err != nil {
		return DebugResult{}, invalid()
	}
	creds, err := s.openCredentials(row)
	if err != nil {
		return DebugResult{}, err
	}
	client := debugClient(target.Scheme, s.allowLocal, time.Duration(row.TimeoutMS)*time.Millisecond)
	req, err := http.NewRequestWithContext(ctx, endpoint.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		return DebugResult{}, invalid()
	}
	applyHeaders(req, row.Headers, endpoint.Headers, len(body) > 0)
	applyAuth(req, creds, row.AuthType)
	started := s.now()
	resp, callErr := client.Do(req)
	elapsed := s.now().Sub(started).Milliseconds()
	code := 0
	reqBytes := len(body)
	respBytes := 0
	result := DebugResult{LatencyMS: elapsed}
	result.Request.Method = endpoint.Method
	result.Request.Path = target.EscapedPath()
	result.Request.Headers = debugHeaders(req.Header, creds, row.AuthType)
	if callErr == nil {
		defer resp.Body.Close()
		code = resp.StatusCode
		limited, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024+1))
		if readErr != nil {
			callErr = readErr
		} else {
			respBytes = len(limited)
			if len(limited) > 64*1024 {
				limited = limited[:64*1024]
				result.Truncated = true
			}
			if json.Unmarshal(limited, &result.Response) != nil {
				result.Response = nil
				result.ResponseText = string(limited)
			}
		}
	}
	result.StatusCode = code
	result.LatencyMS = elapsed
	if err := s.recordDebug(ctx, actor, id, eid, traceID, code, elapsed, reqBytes, respBytes, callErr); err != nil {
		return DebugResult{}, err
	}
	return result, nil
}

func debugHeaders(headers http.Header, credentials map[string]string, authType string) map[string]string {
	visible := make(map[string]string, len(headers))
	credentialName := ""
	if authType == "api_key" && credentials["location"] == "header" {
		credentialName = credentials["name"]
	}
	for name, values := range headers {
		if strings.EqualFold(name, "Authorization") || (credentialName != "" && strings.EqualFold(name, credentialName)) || len(values) == 0 {
			continue
		}
		visible[name] = strings.Join(values, ", ")
	}
	return visible
}

func (s *Service) recordDebug(ctx context.Context, actor Actor, id, eid int64, traceID string, code int, elapsed int64, reqBytes, respBytes int, callErr error) error {
	log := CallLog{TenantID: actor.TenantID, IntegrationID: id, EndpointID: eid, Caller: "debug", StatusCode: code, LatencyMS: int(elapsed), RequestBytes: reqBytes, ResponseBytes: respBytes, TraceID: traceID, CalledAt: s.now()}
	if callErr != nil {
		log.ErrorCode = "network_error"
	}
	if repo, ok := s.store.(EndpointRepository); ok {
		if err := repo.RecordCall(ctx, log); err != nil {
			return err
		}
	}
	auditEvent := event(actor, eid, "integration.debug", nil, map[string]any{"endpoint_id": eid, "status_code": code, "latency_ms": elapsed})
	if callErr != nil {
		audit.Failure(&auditEvent, ErrUnavailable())
	}
	return s.store.Audit(ctx, auditEvent)
}

func declaredValues(endpoint Endpoint, values map[string]any) (map[string]any, error) {
	declared := map[string]Parameter{}
	for _, p := range endpoint.Parameters {
		declared[p.Name] = p
	}
	for name := range values {
		if _, ok := declared[name]; !ok {
			return nil, invalid()
		}
	}
	for name, p := range declared {
		v, ok := values[name]
		if p.Required && !ok {
			return nil, invalid()
		}
		if ok && !validValue(p.Type, v) {
			return nil, invalid()
		}
	}
	return values, nil
}
func validValue(kind string, v any) bool {
	switch kind {
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "number", "integer":
		n, ok := v.(float64)
		return ok && (kind != "integer" || n == float64(int64(n)))
	}
	return false
}
func renderEndpoint(e Endpoint, values map[string]any) (string, []byte, error) {
	path := e.Path
	for _, p := range e.Parameters {
		if p.In == "path" {
			v, ok := values[p.Name]
			if !ok {
				return "", nil, invalid()
			}
			path = strings.ReplaceAll(path, "{"+p.Name+"}", url.PathEscape(fmt.Sprint(v)))
		}
	}
	u, err := url.Parse(path)
	if err != nil {
		return "", nil, invalid()
	}
	q := u.Query()
	for _, p := range e.Parameters {
		if p.In == "query" {
			if v, ok := values[p.Name]; ok {
				q.Set(p.Name, fmt.Sprint(v))
			}
		}
	}
	u.RawQuery = q.Encode()
	var body []byte
	if len(e.BodyTemplate) > 0 {
		var tree any
		if json.Unmarshal(e.BodyTemplate, &tree) != nil {
			return "", nil, invalid()
		}
		tree = replaceTemplate(tree, e.Parameters, values)
		body, err = json.Marshal(tree)
		if err != nil {
			return "", nil, invalid()
		}
	}
	return u.RequestURI(), body, nil
}
func replaceTemplate(node any, params []Parameter, values map[string]any) any {
	switch v := node.(type) {
	case string:
		for _, p := range params {
			if p.In == "body" {
				if value, ok := values[p.Name]; ok && v == "{{"+p.Name+"}}" {
					return value
				}
			}
		}
		return v
	case []any:
		for i := range v {
			v[i] = replaceTemplate(v[i], params, values)
		}
	case map[string]any:
		for k, x := range v {
			v[k] = replaceTemplate(x, params, values)
		}
	}
	return node
}
func debugClient(scheme string, allowLocal bool, timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return netguard.DialContextScheme(ctx, network, address, scheme, allowLocal)
	}}}
}
func applyAuth(req *http.Request, creds map[string]string, kind string) {
	switch kind {
	case "api_key":
		if creds["location"] == "header" {
			req.Header.Set(creds["name"], creds["value"])
		} else {
			q := req.URL.Query()
			q.Set(creds["name"], creds["value"])
			req.URL.RawQuery = q.Encode()
		}
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+creds["token"])
	case "basic":
		req.SetBasicAuth(creds["username"], creds["password"])
	}
}
