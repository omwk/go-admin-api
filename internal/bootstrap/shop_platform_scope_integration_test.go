package bootstrap

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	identitymodel "github.com/omwk/go-admin-api/internal/modules/identity/model"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/omwk/go-admin-api/internal/modules/shop"
	"github.com/omwk/go-admin-api/internal/modules/shop/repo"
	"github.com/stretchr/testify/require"
)

func TestShopPlatformScopeIntegrationTenantDirectory(t *testing.T) {
	// BE-IDN-041: the directory keeps global platforms and scopes integrations by verified tenant.
	f := newIntegrationHTTPFixture(t, false)
	shopService, err := shop.NewService(newShopStore(f.database), f.store.Authorize)
	require.NoError(t, err)
	require.NoError(t, shop.RegisterRoutes(f.router, f.identityFixture.service, f.profiles, shopService))

	actorA := integration.Actor{TenantID: f.actor.User.TenantID, UserID: f.actor.User.ID}
	createdA, err := f.service.Create(f.ctx, actorA, f.input("tenant-a-integration", "https://1.1.1.1"))
	require.NoError(t, err)

	template := f.template(t, "platform-scope")
	provisioned := f.provision(t, template.ID, "platform-scope-tenant-b")
	tokensB, _ := f.accept(t, provisioned, "platform-scope-tenant-b-admin")
	var userB identitymodel.User
	q, cancel := f.database.WithContext(f.ctx)
	require.NoError(t, q.Select("id, tenant_id, dept_id").Table("sys_user").Where("tenant_id=?", provisioned.TenantID).Take(&userB).Error)
	actorB := integration.Actor{TenantID: provisioned.TenantID, UserID: userB.ID}
	createdB, err := f.service.Create(f.ctx, actorB, f.input("tenant-b-integration", "https://1.1.1.1"))
	require.NoError(t, err)
	ctxB, err := f.store.Authorize(f.ctx, actorB.TenantID, actorB.UserID)
	require.NoError(t, err)
	_, err = newShopStore(f.database).Platforms(ctxB)
	require.NoError(t, err)

	responseB, envelopeB := shopHTTPRequest(t, f.router, http.MethodGet, "/api/v1/admin/platforms", nil, tokensB.AccessToken)
	require.Equal(t, http.StatusOK, responseB.Code, responseB.Body.String())
	require.Contains(t, string(envelopeB.Data), integration.PlatformCode(createdB.ID))
	require.NotContains(t, string(envelopeB.Data), "tenant-a-integration")
	assertGlobalPlatforms(t, envelopeB.Data)
	t.Logf("tenant B directory response: %s", envelopeB.Data)

	responseA, envelopeA := shopHTTPRequest(t, f.router, http.MethodGet, "/api/v1/admin/platforms", nil, f.bearer)
	require.Equal(t, http.StatusOK, responseA.Code, responseA.Body.String())
	require.Contains(t, string(envelopeA.Data), integration.PlatformCode(createdA.ID))
	require.NotContains(t, string(envelopeA.Data), "tenant-b-integration")
	assertGlobalPlatforms(t, envelopeA.Data)
	t.Logf("tenant A directory response: %s", envelopeA.Data)

	var platformID int64
	require.NoError(t, q.Raw("SELECT id FROM platform WHERE code=?", integration.PlatformCode(createdA.ID)).Row().Scan(&platformID))
	cancel()
	platformShop, err := shopService.Create(f.ctx, shop.Actor{TenantID: actorA.TenantID, UserID: actorA.UserID, DepartmentID: f.actor.User.DepartmentID}, shop.CreateRequest{
		PlatformID: platformID, Name: "tenant-a-shop", ExternalShopID: "tenant-a-shop-ext", Timezone: "UTC", Currency: "CNY",
	})
	require.NoError(t, err)
	require.NoError(t, f.service.Delete(f.ctx, actorA, createdA.ID))
	responseA, envelopeA = shopHTTPRequest(t, f.router, http.MethodGet, "/api/v1/admin/platforms", nil, f.bearer)
	require.Equal(t, http.StatusOK, responseA.Code, responseA.Body.String())
	require.NotContains(t, string(envelopeA.Data), "tenant-a-integration")

	shops, _, err := newShopStore(f.database).Shops(mustAuthorizeShopActor(t, f, actorA), actorA.TenantID, repo.Page{Number: 1, Size: 20, Sort: "-created_at"})
	require.NoError(t, err)
	var found bool
	for _, row := range shops {
		if row.ID == platformShop.ID {
			found = true
			require.Equal(t, "tenant-a-integration", row.PlatformName)
		}
	}
	require.True(t, found)
	t.Logf("deleted integration hidden; existing shop %d still resolves platform_name=%q", platformShop.ID, "tenant-a-integration")
}

func assertGlobalPlatforms(t *testing.T, data json.RawMessage) {
	t.Helper()
	for _, code := range []string{"shopee", "taobao", "shopify"} {
		require.Contains(t, string(data), fmt.Sprintf(`"code":"%s"`, code))
	}
}

func mustAuthorizeShopActor(t *testing.T, f *integrationHTTPFixture, actor integration.Actor) context.Context {
	t.Helper()
	ctx, err := f.store.Authorize(f.ctx, actor.TenantID, actor.UserID)
	require.NoError(t, err)
	return ctx
}
