package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/omwk/go-admin-api/internal/kernel/errs"
)

type proxyValidationError struct{ message string }

func (e proxyValidationError) Error() string { return e.message }

func (h *OpenHandler) proxyRoute(w http.ResponseWriter, r *http.Request, traceID, requestID string, principal Principal, route Route, pathValues map[string]string) {
	call := h.calls.NewCall(principal, route, traceID, requestID, h.auth.source(r))
	w.Header().Set("X-Call-Id", call.ID)
	if trial, ok := r.Context().Value(trialContextKey{}).(trialContext); ok {
		call.ChargeSource = "manual_test"
		if route.ID != trial.route.ID || principal.ClientID != trial.client.ID {
			h.write(w, traceID, requestID, nil, RouteUnavailable())
			return
		}
	}
	if route.RouteType != "proxy" || route.TenantID != principal.TenantID || route.IntegrationID == nil || route.EndpointID == nil || h.proxy == nil {
		h.write(w, traceID, requestID, nil, RouteUnavailable())
		return
	}
	allowed, err := h.routes.RouteGranted(r.Context(), principal, route.ID, h.now().UTC())
	if err == nil && !allowed {
		err = errs.New(80104, 403, "未获授权访问此接口")
	}
	if err != nil {
		h.write(w, traceID, requestID, nil, err)
		return
	}
	if err := h.calls.bindRequest(&call, r); err != nil {
		h.write(w, traceID, requestID, nil, err)
		return
	}
	decision, err := h.limits.Take(r.Context(), principal, route.ID)
	writeRateHeaders(w, decision)
	if err != nil {
		h.write(w, traceID, requestID, nil, h.calls.Reject(r.Context(), call, err))
		return
	}
	values, err := proxyInput(r, pathValues)
	if err != nil {
		h.write(w, traceID, requestID, nil, err)
		return
	}
	values.TenantID, values.IntegrationID, values.EndpointID, values.TraceID = principal.TenantID, *route.IntegrationID, *route.EndpointID, traceID
	data, err := h.calls.RunRawRequest(r.Context(), &call, func(ctx context.Context) (json.RawMessage, error) {
		response, err := h.proxy.ExecuteProxy(ctx, values)
		if err != nil {
			return nil, err
		}
		if response.Failure != "" {
			return nil, proxyFailure(response)
		}
		if err := h.recheckProxy(ctx, principal, route); err != nil {
			return nil, err
		}
		if !json.Valid(response.Body) {
			return json.Marshal(map[string]string{"raw": string(response.Body)})
		}
		return json.RawMessage(response.Body), nil
	})
	w.Header().Set("X-Call-Id", call.ID)
	if err != nil {
		h.write(w, traceID, requestID, nil, err)
		return
	}
	if !json.Valid(data) {
		h.write(w, traceID, requestID, nil, Unavailable())
		return
	}
	h.write(w, traceID, requestID, json.RawMessage(data), nil)
}

func (h *OpenHandler) recheckProxy(ctx context.Context, principal Principal, original Route) error {
	if err := h.auth.store.Touch(ctx, principal, h.now().UTC()); err != nil {
		return err
	}
	current, err := h.routes.Route(ctx, principal, original.Code)
	if err != nil {
		return err
	}
	if current.ID != original.ID || current.RouteType != "proxy" || current.Version != original.Version {
		return RouteUnavailable()
	}
	allowed, err := h.routes.RouteGranted(ctx, principal, current.ID, h.now().UTC())
	if err != nil {
		return err
	}
	if !allowed {
		return errs.New(80104, 403, "未获授权访问此接口")
	}
	return nil
}

func proxyInput(r *http.Request, pathValues map[string]string) (ProxyRequest, error) {
	input := ProxyRequest{PathValues: pathValues, Query: r.URL.Query()}
	if r.Method != http.MethodPost && r.Method != http.MethodPut && r.Method != http.MethodPatch {
		if r.ContentLength != 0 {
			return ProxyRequest{}, Invalid()
		}
		return input, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
	if err != nil || len(raw) > MaxBodyBytes {
		return ProxyRequest{}, Invalid()
	}
	if len(raw) == 0 {
		return input, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if decoder.Decode(&input.Body) != nil || input.Body == nil || decoder.Decode(&struct{}{}) != io.EOF {
		return ProxyRequest{}, Invalid()
	}
	return input, nil
}

func proxyFailure(response ProxyResponse) error {
	switch response.Failure {
	case "invalid_parameter":
		return proxyValidationError{message: response.Message}
	case "unsupported_auth":
		return errs.New(10002, 501, "该认证方式暂不支持代理")
	case "upstream_status":
		app := errs.New(80201, 502, "上游服务返回错误")
		app.Details = map[string]any{"upstream_status": response.StatusCode}
		return app
	case "timeout", "network":
		return errs.New(80202, 502, "上游服务不可用")
	case "oversize":
		return errs.New(80203, 502, "上游响应过大")
	default:
		return Unavailable()
	}
}
