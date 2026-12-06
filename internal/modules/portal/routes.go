package portal

import (
	"context"

	"github.com/omwk/go-admin-api/internal/modules/gateway"
)

// PublicRoute describes a route available for subscription.
type PublicRoute struct {
	ID           int64  `json:"id"`
	Code         string `json:"code"`
	Name         string `json:"name"`
	Method       string `json:"method"`
	Path         string `json:"path"`
	RouteGroup   string `json:"route_group"`
	BillingMode  string `json:"billing_mode"`
	PriceCents   int64  `json:"price_cents"`
	UnitsPerCall int64  `json:"units_per_call"`
	Currency     string `json:"currency"`
}

// RouteGrant is the owner-visible subscription record.
type RouteGrant struct {
	GrantID      int64  `json:"grant_id"`
	RouteID      int64  `json:"route_id"`
	RouteCode    string `json:"route_code"`
	RouteName    string `json:"route_name"`
	Method       string `json:"method"`
	Path         string `json:"path"`
	Status       string `json:"status"`
	QuotaDaily   int64  `json:"quota_daily"`
	QuotaMonthly int64  `json:"quota_monthly"`
}

// KeyStore reads and updates gateway clients and their owner-scoped grants.
type KeyStore interface {
	GetClient(context.Context, gateway.Actor, int64) (gateway.ClientInfo, error)
	UpdateClient(context.Context, gateway.Actor, int64, gateway.ClientUpdate, int) (gateway.ClientInfo, error)
	RevokeGrant(context.Context, gateway.Actor, int64, int64) error
	ListPublicRoutes(context.Context, int64) ([]PublicRoute, error)
	ListPublicRouteGrants(context.Context, gateway.Actor, int64) ([]RouteGrant, error)
	CreatePublicRouteGrant(context.Context, gateway.Actor, int64, int64) (RouteGrant, error)
}

// Routes lists enabled public routes in the caller's tenant.
func (s *Service) Routes(ctx context.Context, actor Actor) ([]PublicRoute, error) {
	return s.management.ListPublicRoutes(ctx, actor.TenantID)
}

// KeyRoutes lists public route grants for an owned key.
func (s *Service) KeyRoutes(ctx context.Context, actor Actor, id int64) ([]RouteGrant, error) {
	if _, err := s.requireOwnedClient(ctx, actor, id); err != nil {
		return nil, err
	}
	return s.management.ListPublicRouteGrants(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, id)
}

// SubscribeRoute grants an owned key access to an enabled public route.
func (s *Service) SubscribeRoute(ctx context.Context, actor Actor, id, routeID int64) (RouteGrant, error) {
	if id <= 0 || routeID <= 0 {
		return RouteGrant{}, invalidRequest()
	}
	return s.management.CreatePublicRouteGrant(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, id, routeID)
}

// UnsubscribeRoute removes a grant from an owned key.
func (s *Service) UnsubscribeRoute(ctx context.Context, actor Actor, id, grantID int64) error {
	if id <= 0 || grantID <= 0 {
		return invalidRequest()
	}
	return s.management.RevokeGrant(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, id, grantID)
}
