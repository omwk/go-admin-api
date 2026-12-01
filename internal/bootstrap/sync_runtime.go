package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/kernel/cache"
	"github.com/omwk/go-admin-api/internal/kernel/config"
	"github.com/omwk/go-admin-api/internal/kernel/crypto"
	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/modules/connector"
	"github.com/omwk/go-admin-api/internal/modules/connector/platforms/mock"
	"github.com/omwk/go-admin-api/internal/modules/connector/platforms/shopee"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/ingestion"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/omwk/go-admin-api/internal/modules/order"
	"github.com/omwk/go-admin-api/internal/modules/shop"
	syncmodule "github.com/omwk/go-admin-api/internal/modules/sync"
	"github.com/omwk/go-admin-api/internal/modules/sync/repo"
)

func registerSyncRoutes(router *gin.Engine, auth *identity.AuthService, profiles *identity.ProfileService, database *db.DB, shared *cache.Cache, cfg *config.Config) error {
	engine, store, err := newSyncRuntime(database, shared, cfg)
	if err != nil {
		return err
	}
	management, err := syncmodule.NewManagement(store, engine)
	if err != nil {
		return err
	}
	if err := syncmodule.RegisterRoutes(router, auth, profiles, management); err != nil {
		return err
	}
	return syncmodule.RegisterReplayRoutes(router, auth, profiles, store)
}

func newSyncRuntime(database *db.DB, shared *cache.Cache, cfg *config.Config) (*syncmodule.Orchestrator, *syncEngineStore, error) {
	sealer, err := credentialSealer(cfg)
	if err != nil {
		return nil, nil, err
	}
	credentials, err := shop.NewService(newShopStore(database), newAdminStore(database).Authorize, sealer)
	if err != nil {
		return nil, nil, err
	}
	platforms := connector.NewRegistry()
	resolver, err := integration.NewService(&integrationStore{database: database}, sealer, cfg.App.Env == "dev" || cfg.App.Env == "test", time.Now)
	if err != nil {
		return nil, nil, err
	}
	platforms.WithResolver(resolver)
	if err := platforms.Register(mock.New("")); err != nil {
		return nil, nil, err
	}
	if cfg.Shopee.BaseURL != "" {
		adapter, err := shopee.New(cfg.Shopee.BaseURL, nil)
		if err != nil {
			return nil, nil, err
		}
		if err := platforms.Register(adapter); err != nil {
			return nil, nil, err
		}
	}
	return buildSyncRuntime(database, shared, credentials, platforms, cfg.Sync, sealer)
}

func buildSyncRuntime(database *db.DB, shared *cache.Cache, credentials shop.CredentialUsePort, platforms *connector.Registry, settings config.Sync, sealers ...crypto.Sealer) (*syncmodule.Orchestrator, *syncEngineStore, error) {
	var writer *order.Upserter
	if len(sealers) > 0 && sealers[0] != nil {
		var err error
		writer, err = order.NewUpserter(sealers[0], order.MoneyPolicy{})
		if err != nil {
			return nil, nil, err
		}
	}
	handlers := registeredResourceHandlers(writer)
	store := newSyncEngineStore(database, handlers, settings)
	if len(sealers) > 0 && sealers[0] != nil {
		store.rawSealer = sealers[0]
		var err error
		store.rawProtector, err = ingestion.NewRawProtector(sealers[0])
		if err != nil {
			return nil, nil, err
		}
	}
	raw, err := NewRawService(database, func(ctx context.Context, shopID int64) (ingestion.RawIdentity, error) {
		a, err := store.capability(ctx, "raw.save")
		if err != nil {
			return ingestion.RawIdentity{}, err
		}
		if a.ShopID() != shopID {
			return ingestion.RawIdentity{}, syncDenied()
		}
		job, err := store.resolveJob(ctx, a.JobID(), a.RunID(), false)
		return ingestion.RawIdentity{TenantID: a.TenantID(), PlatformID: job.PlatformID}, err
	}, sealers...)
	if err != nil {
		return nil, nil, err
	}
	engine, err := syncmodule.NewOrchestrator(syncmodule.Dependencies{Store: store, Replay: store, Raw: raw, Handlers: handlers,
		Order: orderExecutor(store, shared, credentials, platforms, raw, handlers["order"]),
		Guard: syncGuard(shared, settings), Slice: store.withSyncGrant, Fetch: syncFetch(store, shared, credentials, platforms)})
	return engine, store, err
}

func syncGuard(shared *cache.Cache, settings config.Sync) func(context.Context, repo.Job, func(context.Context) error) error {
	return func(ctx context.Context, job repo.Job, fn func(context.Context) error) (err error) {
		ttl := 30 * time.Second
		grant, _ := ctx.Value(grantKey{}).(schedulingGrant)
		if grant.Class == "replay" {
			ttl = settings.ReplayBatchBudget()
		}
		lease, err := shared.Lock(ctx, fmt.Sprintf("lock:sync:%d:%d:%s", job.TenantID, job.ShopID, job.Resource), ttl)
		if errors.Is(err, cache.ErrLocked) {
			return syncBusy()
		}
		if err != nil {
			return err
		}
		work, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			// Replay must never renew past its configured scheduling slice.
			if grant.Class == "replay" {
				<-work.Done()
				done <- nil
				return
			}
			ticker := time.NewTicker(ttl / 3)
			defer ticker.Stop()
			for {
				select {
				case <-work.Done():
					done <- nil
					return
				case <-ticker.C:
					ok, err := lease.Renew(work, ttl)
					if err != nil || !ok {
						cancel()
						done <- errors.New("sync resource lease lost")
						return
					}
				}
			}
		}()
		err = fn(work)
		cancel()
		err = errors.Join(err, <-done)
		release, cancelRelease := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancelRelease()
		_, releaseErr := lease.Release(release)
		return errors.Join(err, releaseErr)
	}
}

func syncFetch(store *syncEngineStore, shared *cache.Cache, credentials shop.CredentialUsePort, platforms *connector.Registry) func(context.Context, repo.Work, string) (connector.FetchResult, error) {
	return func(ctx context.Context, work repo.Work, cursor string) (connector.FetchResult, error) {
		access, err := store.capability(ctx, "credential.use")
		if err != nil {
			return connector.FetchResult{}, err
		}
		if access.TenantID() != work.Job.TenantID {
			return connector.FetchResult{}, syncDenied()
		}
		platform, ok, err := platforms.Resolve(ctx, work.Job.PlatformCode)
		if err != nil {
			return connector.FetchResult{}, err
		}
		if !ok {
			return connector.FetchResult{}, &connector.PlatformError{Kind: connector.ErrInvalidRequest}
		}
		key := fmt.Sprintf("sync:bucket:%d:%d", work.Job.TenantID, work.Job.ShopID)
		allowed, _, retry, err := shared.TokenBucket(ctx, key, 5, 5)
		if err != nil {
			return connector.FetchResult{}, err
		}
		if !allowed {
			return connector.FetchResult{}, &connector.PlatformError{Kind: connector.ErrRateLimited, RetryAfterSeconds: int(math.Ceil(retry.Seconds()))}
		}
		var credential connector.Credential
		if !connector.IsIntegration(work.Job.PlatformCode) {
			credential, err = syncShopCredential(ctx, credentials, work)
			if err != nil {
				return connector.FetchResult{}, err
			}
			defer func() {
				for _, value := range credential.Values {
					clear(value)
				}
			}()
			fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			ctx = fetchCtx
		}
		result, err := platform.Fetch(ctx, credential, connector.FetchRequest{Resource: connector.ResourceType(work.Job.Resource), Cursor: cursor, PageSize: work.Job.PageSize})
		var failure *connector.PlatformError
		if errors.As(err, &failure) && failure.Kind == connector.ErrRateLimited {
			if deferErr := shared.DeferBucket(ctx, key, time.Duration(max(1, failure.RetryAfterSeconds))*time.Second); deferErr != nil {
				return connector.FetchResult{}, deferErr
			}
		}
		return result, err
	}
}

func syncShopCredential(ctx context.Context, credentials shop.CredentialUsePort, work repo.Work) (connector.Credential, error) {
	credential, err := credentials.UseCredential(ctx, work.Access)
	var app *errs.AppError
	if errors.As(err, &app) && (app.Code == 30101 || app.Code == errs.ErrNotFound || app.Code == 30302 || app.Code == 30303) {
		return connector.Credential{}, &connector.PlatformError{Kind: connector.ErrAuthExpired}
	}
	return connector.Credential{Kind: credential.Kind, Values: credential.Values}, err
}
