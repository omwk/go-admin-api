package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/omwk/go-admin-api/internal/modules/portal"
	"github.com/redis/go-redis/v9"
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

func (s *gatewayStore) GetPublicRoute(ctx context.Context, tenantID, id int64) (portal.RouteDetail, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var row struct {
		portal.PublicRoute
		RouteType  string
		EndpointID *int64
		Parameters []byte
	}
	err := q.Table("api_route r").Select("r.id,r.code,r.name,r.method,r.path,r.route_group,r.billing_mode,r.price_cents,r.units_per_call,r.currency,r.route_type,r.endpoint_id,e.parameters").
		Joins("LEFT JOIN integration_endpoint e ON e.tenant_id=r.tenant_id AND e.id=r.endpoint_id").
		Where("r.tenant_id=? AND r.id=? AND r.visibility='public' AND r.status='enabled'", tenantID, id).Take(&row).Error
	if err != nil {
		return portal.RouteDetail{}, gatewayDBError(err)
	}
	detail := portal.RouteDetail{PublicRoute: row.PublicRoute, Parameters: []portal.RouteParameter{}, Sample: portal.RouteSample{Query: map[string]any{}, Body: map[string]any{}}}
	if row.RouteType == "proxy" {
		var declared []integration.Parameter
		if err := json.Unmarshal(row.Parameters, &declared); err != nil {
			return portal.RouteDetail{}, gateway.Unavailable()
		}
		for _, item := range declared {
			detail.Parameters = append(detail.Parameters, portal.RouteParameter{Name: item.Name, In: item.In, Required: item.Required,
				Type: item.Type, Example: item.Example, Description: item.Description})
			if item.Example != "" {
				switch item.In {
				case "query":
					detail.Sample.Query[item.Name] = item.Example
				case "body":
					detail.Sample.Body[item.Name] = item.Example
				}
			}
		}
	} else {
		detail.Parameters = nativeRouteParameters(row.Code)
		for _, parameter := range detail.Parameters {
			if parameter.Example != "" && parameter.In == "query" {
				detail.Sample.Query[parameter.Name] = parameter.Example
			}
		}
	}
	return detail, nil
}

func nativeRouteParameters(code string) []portal.RouteParameter {
	switch code {
	case "usage.read":
		return []portal.RouteParameter{{Name: "date", In: "query", Required: false, Type: "string", Example: "2026-12-08", Description: "查询日期，格式为 YYYY-MM-DD"}}
	case "order.status":
		return []portal.RouteParameter{{Name: "id", In: "path", Required: true, Type: "string", Example: "order-public-id", Description: "订单公开标识"}}
	default:
		return []portal.RouteParameter{}
	}
}

func (s *gatewayStore) HasPublicRouteGrant(ctx context.Context, actor gateway.Actor, client, routeID int64) (bool, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var count int64
	err := q.Table("api_client_route g").Joins("JOIN api_client c ON c.tenant_id=g.tenant_id AND c.id=g.client_id").
		Joins("JOIN api_route r ON r.tenant_id=g.tenant_id AND r.id=g.route_id").
		Where("g.tenant_id=? AND g.client_id=? AND c.owner_user_id=? AND g.route_id=? AND g.status='active' AND (g.expires_at IS NULL OR g.expires_at>now()) AND r.visibility='public' AND r.status='enabled'", actor.TenantID, client, actor.UserID, routeID).
		Count(&count).Error
	return count == 1, gatewayDBError(err)
}

type portalTryLimiter struct{ client *redis.Client }

func (l portalTryLimiter) Allow(ctx context.Context, actor portal.Actor) (bool, error) {
	now := time.Now().UTC()
	window := now.Unix() / 60
	key := "portal:try:" + strconv.FormatInt(actor.TenantID, 10) + ":" + strconv.FormatInt(actor.UserID, 10) + ":" + strconv.FormatInt(window, 10)
	count, err := l.client.Eval(ctx, `local count=redis.call('INCR',KEYS[1]); if count==1 then redis.call('EXPIRE',KEYS[1],65) end; return count`, []string{key}).Int64()
	if err != nil {
		return false, err
	}
	return count <= 30, nil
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
