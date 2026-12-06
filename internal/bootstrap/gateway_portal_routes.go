package bootstrap

import (
	"context"
	"errors"

	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
	"github.com/omwk/go-admin-api/internal/modules/portal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	portalRouteColumns   = "id,code,name,method,path,route_group,billing_mode,price_cents,units_per_call,currency"
	portalRouteAvailable = "tenant_id=? AND visibility='public' AND status='enabled'"
)

func (s *gatewayStore) ListPublicRoutes(ctx context.Context, tenantID int64) ([]portal.PublicRoute, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	out := []portal.PublicRoute{}
	err := q.Table("api_route").Select(portalRouteColumns).Where(portalRouteAvailable, tenantID).Order("id").Find(&out).Error
	return out, gatewayDBError(err)
}

func (s *gatewayStore) ListPublicRouteGrants(ctx context.Context, actor gateway.Actor, client int64) ([]portal.RouteGrant, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	out := []portal.RouteGrant{}
	err := q.Table("api_client_route g").Select(`g.id AS grant_id,g.route_id,r.code AS route_code,r.name AS route_name,
		r.method,r.path,g.status,g.quota_daily,g.quota_monthly`).
		Joins("JOIN api_route r ON r.tenant_id=g.tenant_id AND r.id=g.route_id AND r.visibility='public'").
		Joins("JOIN api_client c ON c.tenant_id=g.tenant_id AND c.id=g.client_id").
		Where("g.tenant_id=? AND g.client_id=? AND c.owner_user_id=?", actor.TenantID, client, actor.UserID).
		Order("r.code,g.id").Find(&out).Error
	return out, gatewayDBError(err)
}

func (s *gatewayStore) CreatePublicRouteGrant(ctx context.Context, actor gateway.Actor, client, routeID int64) (out portal.RouteGrant, err error) {
	err = s.Transaction(ctx, func(tx context.Context) error {
		if err := s.lockRouteGrantClient(tx, actor, client); err != nil {
			return err
		}
		q, cancel := s.database.WithContext(tx)
		defer cancel()
		var route portal.PublicRoute
		// Hold the route's eligibility through the grant and audit commit.
		err := q.Table("api_route").Select("id,code,name,method,path").Clauses(clause.Locking{Strength: "SHARE"}).
			Where(portalRouteAvailable, actor.TenantID).Where("id=?", routeID).Take(&route).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return gateway.RouteUnavailable()
		}
		if err != nil {
			return gatewayDBError(err)
		}
		result := q.Raw(`INSERT INTO api_client_route(tenant_id,client_id,route_id,granted_by)
			VALUES (?,?,?,?) ON CONFLICT (client_id,route_id) DO NOTHING
			RETURNING id AS grant_id,status,quota_daily,quota_monthly`, actor.TenantID, client, route.ID, actor.UserID).Scan(&out)
		if result.Error != nil {
			return gatewayDBError(result.Error)
		}
		if result.RowsAffected == 0 {
			return errs.New(10004, 409, "路由已订阅")
		}
		out.RouteID, out.RouteCode, out.RouteName = route.ID, route.Code, route.Name
		out.Method, out.Path = route.Method, route.Path
		return s.auditRouteGrant(tx, actor, client, route.ID, out.Status, gateway.QuotaLimits{Daily: out.QuotaDaily, Monthly: out.QuotaMonthly})
	})
	return out, err
}
