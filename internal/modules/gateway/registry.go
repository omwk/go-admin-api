package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Capability declares a code-reviewed public method, path and bounded handler.
type Capability struct{ Code, Method, Path, Group string }

// Capabilities declares public handlers available for route management and trials.
func Capabilities() []Capability {
	return []Capability{
		{Code: "order.status", Method: "GET", Path: "/open/v1/orders/:id/status", Group: "orders"},
		{Code: "usage.read", Method: "GET", Path: "/open/v1/usage", Group: "usage"},
	}
}

// Route is primary-state configuration for an explicitly registered capability.
type Route struct {
	ID              int64   `json:"id"`
	TenantID        int64   `json:"-"`
	CreatedBy       int64   `json:"created_by"`
	RouteType       string  `json:"route_type"`
	IntegrationID   *int64  `json:"integration_id"`
	IntegrationName *string `json:"integration_name" gorm:"->"`
	EndpointID      *int64  `json:"endpoint_id"`
	EndpointCode    *string `json:"endpoint_code" gorm:"->"`
	Code            string  `json:"code"`
	Name            string  `json:"name"`
	Capability      string  `json:"capability"`
	Method          string  `json:"method"`
	Path            string  `json:"path"`
	RouteGroup      string  `json:"route_group"`
	Visibility      string  `json:"visibility"`
	Status          string  `json:"status"`
	BillingMode     string  `json:"billing_mode"`
	PriceCents      int64   `json:"price_cents"`
	UnitsPerCall    int64   `json:"units_per_call"`
	Currency        string  `json:"currency"`
	Version         int     `json:"version"`
}

// RouteMatcher finds public routes using a method and a parameterized path.
type RouteMatcher interface {
	MatchRoute(context.Context, string, string) ([]Route, error)
}

// ProxyRequest contains the client values accepted by a declared endpoint.
type ProxyRequest struct {
	TenantID, IntegrationID, EndpointID int64
	TraceID                             string
	PathValues                          map[string]string
	Query                               map[string][]string
	Body                                map[string]any
}

// ProxyResponse contains upstream data and metadata without request or response logging.
type ProxyResponse struct {
	StatusCode   int
	Body         []byte
	RequestBytes int
	Failure      string
	Message      string
}

// ProxyExecutor executes one tenant-scoped integration endpoint.
type ProxyExecutor interface {
	ExecuteProxy(context.Context, ProxyRequest) (ProxyResponse, error)
}

// RouteStore supplies uncached route gates and application grants.
type RouteStore interface {
	Route(context.Context, Principal, string) (Route, error)
	RouteGranted(context.Context, Principal, int64, time.Time) (bool, error)
}

// OpenOrderStatus is an independent public DTO, not an internal order projection.
type OpenOrderStatus struct {
	ID        string    `json:"id"`
	OrderNo   string    `json:"order_no"`
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
}

// OrderStatusReader verifies application resource ceilings before returning public facts.
type OrderStatusReader interface {
	OrderStatus(context.Context, Principal, string) (OpenOrderStatus, error)
}

func registeredRoute(route Route, capability Capability) bool {
	return route.Code == capability.Code && route.Capability == capability.Code &&
		route.Method == capability.Method && route.Path == capability.Path &&
		route.RouteGroup == capability.Group && route.Visibility == "public" &&
		route.Status == "enabled" && validPricing(route)
}

func matchCapability(r *http.Request) (Capability, string, bool) {
	if r == nil || r.URL == nil || strings.ContainsAny(r.URL.EscapedPath(), "%\\") {
		return Capability{}, "", false
	}
	for _, capability := range Capabilities() {
		if r.Method != capability.Method {
			continue
		}
		template := strings.Split(capability.Path, "/")
		parts := strings.Split(r.URL.Path, "/")
		if len(template) != len(parts) {
			continue
		}
		id, matched := "", true
		for i, part := range template {
			if part == ":id" {
				id = parts[i]
				matched = matched && id != "" && id != "." && id != ".."
			} else {
				matched = matched && part == parts[i]
			}
		}
		if matched {
			return capability, id, true
		}
	}
	return Capability{}, "", false
}

func validateCapability(route Route) error {
	for _, capability := range Capabilities() {
		if route.Code == capability.Code && route.Capability == capability.Code && route.Method == capability.Method && route.Path == capability.Path && route.RouteGroup == capability.Group && validPricing(route) {
			return nil
		}
	}
	return errors.New("gateway route capability is not registered")
}

func validateRoute(route Route) error {
	if route.RouteType == "" {
		route.RouteType = "native"
	}
	if route.Method == "" || route.Path == "" || !strings.HasPrefix(route.Path, "/open/v1/") {
		return errors.New("invalid gateway route path or method")
	}
	if route.RouteType == "native" {
		if route.IntegrationID != nil || route.EndpointID != nil {
			return errors.New("native route cannot bind an integration endpoint")
		}
		return validateCapability(route)
	}
	if route.RouteType != "proxy" || route.IntegrationID == nil || *route.IntegrationID <= 0 || route.EndpointID == nil || *route.EndpointID <= 0 || route.Capability != route.Code {
		return errors.New("invalid proxy route binding")
	}
	if route.Method != "GET" && route.Method != "HEAD" && route.Method != "POST" && route.Method != "PUT" && route.Method != "PATCH" && route.Method != "DELETE" {
		return errors.New("invalid proxy route method")
	}
	return nil
}
