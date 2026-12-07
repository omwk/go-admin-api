package bootstrap

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/kernel/cache"
	"github.com/omwk/go-admin-api/internal/kernel/config"
	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/kernel/httpx"
	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/omwk/go-admin-api/internal/modules/portal"
	"github.com/redis/go-redis/v9"
)

func registerTradeAndGatewayRoutes(router *gin.Engine, auth *identity.AuthService, profiles *identity.ProfileService, database *db.DB, shared *cache.Cache, cfg *config.Config) error {
	if err := registerTradeModules(router, auth, profiles, database, shared, cfg); err != nil {
		return err
	}
	return registerGatewayRoutes(router, auth, profiles, database, cfg)
}

func registerGatewayRoutes(router *gin.Engine, auth *identity.AuthService, profiles *identity.ProfileService, database *db.DB, cfg *config.Config) error {
	sealer, err := credentialSealer(cfg)
	if err != nil {
		return err
	}
	store := &gatewayStore{database: database}
	lifecycle, err := gateway.NewService(store, sealer, time.Now)
	if err != nil {
		return err
	}
	resources, err := gateway.NewResourceService(store)
	if err != nil {
		return err
	}
	observations, err := gateway.NewObservationService(store, time.Now, cfg.Tenant.PlatformID, func(ctx context.Context) (*gateway.OpenHandler, func() error, error) {
		handler, closeHandler, err := NewOpenGateway(ctx, database, cfg)
		if err != nil {
			return nil, nil, err
		}
		open, ok := handler.(*gateway.OpenHandler)
		if !ok {
			return nil, nil, errors.Join(gateway.Unavailable(), closeHandler())
		}
		return open, closeHandler, nil
	})
	if err != nil {
		return err
	}
	info := gateway.Info{PublicBaseURL: cfg.Gateway.PublicBaseURL, AllowedOrigins: cfg.Gateway.AllowedOrigins}
	if err := gateway.RegisterAdminRoutes(router, auth, profiles, lifecycle, store, resources, newIdempotencyStore(database), info, observations); err != nil {
		return err
	}
	money, err := billing.NewService(&billingStore{database: database}, time.Now)
	if err != nil {
		return err
	}
	portalService, err := portal.NewService(&portalStore{database: database}, money, lifecycle, store, observations)
	if err != nil {
		return err
	}
	tryLimiter := portalTryLimiter{client: redis.NewClient(&redis.Options{Addr: cfg.Redis.Addr, Password: cfg.Redis.Password, DB: cfg.Redis.DB,
		PoolSize: cfg.Redis.PoolSize, MinIdleConns: cfg.Redis.MinIdleConns, MaxRetries: -1,
		DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second, PoolTimeout: time.Second, ContextTimeoutEnabled: true})}
	if err := portal.RegisterRoutes(router, auth, portalService, newIdempotencyStore(database), info.PublicBaseURL, tryLimiter); err != nil {
		return err
	}
	reports, err := newBillingReconciler(database, time.Now)
	if err != nil {
		return err
	}
	if err := billing.RegisterAdminRoutes(router, auth, profiles, money, newIdempotencyStore(database), reports); err != nil {
		return err
	}
	statements, err := billing.NewStatementService(&billingStatementStore{database: database}, time.Now)
	if err != nil {
		return err
	}
	return billing.RegisterStatementRoutes(router, auth, profiles, statements, newIdempotencyStore(database))
}

// NewOpenGateway builds a separate HMAC stack and its dedicated nonce pool.
func NewOpenGateway(ctx context.Context, database *db.DB, cfg *config.Config) (http.Handler, func() error, error) {
	if database == nil || cfg == nil {
		return nil, nil, errors.New("open gateway dependencies required")
	}
	sealer, err := credentialSealer(cfg)
	if err != nil {
		return nil, nil, err
	}
	source, err := httpx.NewSourceResolver(cfg.App.TrustedProxies)
	if err != nil {
		return nil, nil, err
	}
	nonces, err := newGatewayNonces(ctx, cfg.Redis)
	if err != nil {
		return nil, nil, err
	}
	store := &gatewayStore{database: database}
	auth, err := gateway.NewAuthenticator(store, nonces, sealer, source, time.Now)
	if err != nil {
		return nil, nil, errors.Join(err, nonces.Close())
	}
	orders, err := NewGatewayOrderReader(database)
	if err != nil {
		return nil, nil, errors.Join(err, nonces.Close())
	}
	calls, err := newGatewayCalls(database, cfg)
	if err != nil {
		return nil, nil, errors.Join(err, nonces.Close())
	}
	limiter, err := newGatewayLimiter(nonces.client, cfg.Gateway)
	if err != nil {
		return nil, nil, errors.Join(err, nonces.Close())
	}
	charges, err := newGatewayBilling(database, time.Now)
	if err != nil {
		return nil, nil, errors.Join(err, nonces.Close())
	}
	open, err := gateway.NewOpenHandler(auth, store, orders, calls, limiter, time.Now, charges)
	if err != nil {
		return nil, nil, errors.Join(err, nonces.Close())
	}
	integrationService, err := integration.NewService(&integrationStore{database: database}, sealer, cfg.App.Env == "dev" || cfg.App.Env == "test", time.Now)
	if err != nil {
		return nil, nil, errors.Join(err, nonces.Close())
	}
	open.SetProxyExecutor(gatewayProxyExecutor{service: integrationService})
	return open, nonces.Close, nil
}
