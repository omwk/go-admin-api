package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/kernel/logger"
)

var correlationID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

type openEnvelope struct {
	Code      int            `json:"code"`
	Message   string         `json:"message"`
	Data      any            `json:"data,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	TraceID   string         `json:"trace_id"`
	RequestID string         `json:"request_id,omitempty"`
}

// OpenHandler owns a middleware stack separate from management and share.
type OpenHandler struct {
	auth    *Authenticator
	routes  RouteStore
	orders  OrderStatusReader
	calls   *CallService
	limits  RateLimiter
	now     func() time.Time
	wallets WalletPort
	proxy   ProxyExecutor
}

// SetProxyExecutor installs integration execution without changing native dependencies.
func (h *OpenHandler) SetProxyExecutor(executor ProxyExecutor) { h.proxy = executor }

// NewOpenHandler accepts only explicit public service ports.
func NewOpenHandler(auth *Authenticator, routes RouteStore, orders OrderStatusReader, calls *CallService, limits RateLimiter, now func() time.Time, wallets ...WalletPort) (*OpenHandler, error) {
	if auth == nil || routes == nil || orders == nil || calls == nil || limits == nil || now == nil {
		return nil, errors.New("gateway open dependencies are required")
	}
	h := &OpenHandler{auth: auth, routes: routes, orders: orders, calls: calls, limits: limits, now: now}
	if len(wallets) > 0 {
		h.wallets = wallets[0]
	}
	return h, nil
}

// Dispatch selects open requests before either application's middleware stack runs.
func Dispatch(open, admin http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/open" || strings.HasPrefix(r.URL.Path, "/open/") {
			open.ServeHTTP(w, r)
			return
		}
		admin.ServeHTTP(w, r)
	})
}

func (h *OpenHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	traceID, requestID := ulid.Make().String(), r.Header.Get("X-Request-Id")
	if !correlationID.MatchString(requestID) {
		requestID = ""
	}
	r = r.WithContext(logger.WithTraceID(r.Context(), traceID))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Request-Id", traceID)
	w.Header().Set("Referrer-Policy", "no-referrer")
	defer func() {
		if recover() != nil {
			h.write(w, traceID, requestID, nil, errs.New(10002, 500, "服务处理失败"))
		}
	}()
	if r.Method == "GET" && (r.URL.Path == "/open/v1/balance" || strings.HasPrefix(r.URL.Path, "/open/v1/calls/")) || r.Method == "POST" && r.URL.Path == "/open/v1/recharge-code" {
		h.financial(w, r, traceID, requestID)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/open/v1/usage" {
		h.builtin(w, r, traceID, requestID)
		return
	}
	var capability Capability
	id := ""
	var route Route
	var candidates []Route
	var err error
	matched := false
	if matcher, ok := h.routes.(RouteMatcher); ok {
		candidates, err = matcher.MatchRoute(r.Context(), r.Method, r.URL.Path)
		if err != nil {
			h.write(w, traceID, requestID, nil, err)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), matchedRouteContextKey{}, candidates))
		matched = true
	} else {
		var ok bool
		capability, id, ok = matchCapability(r)
		if !ok {
			h.write(w, traceID, requestID, nil, RouteUnavailable())
			return
		}
	}
	principal, err := h.auth.Authenticate(r.Context(), r)
	if err != nil {
		h.write(w, traceID, requestID, nil, h.rejectTrial(w, r, traceID, requestID, err))
		return
	}
	if matched {
		candidates, _ := r.Context().Value(matchedRouteContextKey{}).([]Route)
		for _, candidate := range candidates {
			if candidate.TenantID == principal.TenantID {
				if _, ok := routePathValues(candidate.Path, r.URL.Path); !ok {
					continue
				}
				route = candidate
				break
			}
		}
		if route.ID == 0 {
			h.write(w, traceID, requestID, nil, RouteUnavailable())
			return
		}
		if strings.ContainsAny(r.URL.EscapedPath(), "%\\") {
			h.write(w, traceID, requestID, nil, RouteUnavailable())
			return
		}
		if route.RouteType == "proxy" {
			pathValues, _ := routePathValues(route.Path, r.URL.Path)
			h.proxyRoute(w, r, traceID, requestID, principal, route, pathValues)
			return
		}
		for _, registered := range Capabilities() {
			if registered.Code == route.Capability {
				capability = registered
				break
			}
		}
		if capability.Code == "" {
			h.write(w, traceID, requestID, nil, RouteUnavailable())
			return
		}
		pathValues, _ := routePathValues(route.Path, r.URL.Path)
		if value, ok := pathValues["id"]; ok {
			id = value
		}
		r = r.WithContext(context.WithValue(r.Context(), matchedRouteContextKey{}, route))
	}
	h.order(w, r, traceID, requestID, principal, capability, id)
}

type matchedRouteContextKey struct{}

func routePathValues(pattern, path string) (map[string]string, bool) {
	want, got := strings.Split(pattern, "/"), strings.Split(path, "/")
	if len(want) != len(got) {
		return nil, false
	}
	values := make(map[string]string)
	for index, part := range want {
		if strings.HasPrefix(part, ":") {
			if got[index] == "" || got[index] == "." || got[index] == ".." {
				return nil, false
			}
			values[strings.TrimPrefix(part, ":")] = got[index]
		} else if part != got[index] {
			return nil, false
		}
	}
	return values, true
}

func (h *OpenHandler) order(w http.ResponseWriter, r *http.Request, traceID, requestID string, principal Principal, capability Capability, id string) {
	var err error
	route, ok := r.Context().Value(matchedRouteContextKey{}).(Route)
	if !ok {
		route, err = h.routes.Route(r.Context(), principal, capability.Code)
		if err != nil {
			h.write(w, traceID, requestID, nil, h.rejectTrial(w, r, traceID, requestID, err))
			return
		}
	}
	call := h.calls.NewCall(principal, route, traceID, requestID, h.auth.source(r))
	if trial, ok := r.Context().Value(trialContextKey{}).(trialContext); ok {
		call.ChargeSource = "manual_test"
		if route.ID != trial.route.ID || principal.ClientID != trial.client.ID {
			err = RouteUnavailable()
		}
	}
	w.Header().Set("X-Call-Id", call.ID)
	if err == nil && (!registeredRoute(route, capability) || route.TenantID != principal.TenantID) {
		err = RouteUnavailable()
	}
	if err == nil {
		var allowed bool
		allowed, err = h.routes.RouteGranted(r.Context(), principal, route.ID, h.now().UTC())
		if err == nil && !allowed {
			err = errs.New(80104, 403, "未获授权访问此接口")
		}
	}
	if err != nil {
		if call.ManualTest() {
			err = h.calls.Reject(r.Context(), call, err)
		}
		h.write(w, traceID, requestID, nil, err)
		return
	}
	if _, err := ulid.ParseStrict(id); err != nil || r.URL.RawQuery != "" {
		h.write(w, traceID, requestID, nil, h.calls.Reject(r.Context(), call, Invalid()))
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
	data, err := h.calls.RunRequest(r.Context(), &call, func(ctx context.Context) (OpenOrderStatus, error) {
		status, err := h.orders.OrderStatus(ctx, principal, id)
		if err == nil {
			err = h.recheck(r.WithContext(ctx), principal, route, capability)
		}
		return status, err
	}, func(ctx context.Context, _ Call) error {
		_, err := h.orders.OrderStatus(ctx, principal, id)
		if err != nil {
			return err
		}
		return h.recheck(r.WithContext(ctx), principal, route, capability)
	})
	w.Header().Set("X-Call-Id", call.ID)
	h.write(w, traceID, requestID, data, err)
}

func (h *OpenHandler) recheck(r *http.Request, principal Principal, original Route, capability Capability) error {
	if err := h.auth.store.Touch(r.Context(), principal, h.now().UTC()); err != nil {
		return err
	}
	route, err := h.routes.Route(r.Context(), principal, capability.Code)
	if err != nil {
		return err
	}
	if !registeredRoute(route, capability) || route.Version != original.Version {
		return RouteUnavailable()
	}
	allowed, err := h.routes.RouteGranted(r.Context(), principal, route.ID, h.now().UTC())
	if err != nil {
		return err
	}
	if !allowed {
		return errs.New(80104, 403, "未获授权访问此接口")
	}
	return nil
}

func (*OpenHandler) write(w http.ResponseWriter, traceID, requestID string, data any, err error) {
	envelope := openEnvelope{Code: 0, Message: "ok", Data: data, TraceID: traceID, RequestID: requestID}
	status := 200
	if err != nil {
		app := errs.From(PublicError(err))
		envelope.Code, envelope.Message, envelope.Data, status = app.Code, app.Message, nil, app.HTTPStatus
		envelope.Details = app.Details
		if app.Code == 80201 && app.HTTPStatus == 502 {
			envelope.Data, envelope.Details = app.Details, nil
		}
		var limited *LimitError
		if errors.As(err, &limited) {
			writeRateHeaders(w, limited.Decision)
		}
	}
	body, encodeErr := json.Marshal(envelope)
	if encodeErr != nil {
		http.Error(w, "服务处理失败", 500)
		return
	}
	w.WriteHeader(status)
	if _, err := w.Write(body); err != nil {
		return
	}
}
