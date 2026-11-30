package bootstrap

import (
	"context"

	"github.com/omwk/go-admin-api/internal/modules/integration"
)

// SyncPlatform projects the definition and its enabled resources inside the mutation transaction.
func (s *integrationStore) SyncPlatform(ctx context.Context, tenant, id int64) error {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	return integrationMutationError(q.Exec(`
INSERT INTO platform (code, name, auth_type, capabilities, config_schema, status)
SELECT ?, i.name, i.auth_type,
       jsonb_build_object('resources', COALESCE((
           SELECT jsonb_agg(e.resource ORDER BY e.resource)
           FROM integration_endpoint e
           WHERE e.tenant_id=i.tenant_id AND e.integration_id=i.id
             AND e.status='active' AND e.resource IS NOT NULL
       ), '[]'::jsonb), 'token_refresh', false),
       '{}'::jsonb, CASE WHEN i.status='active' THEN 'active' ELSE 'disabled' END
FROM integration i WHERE i.tenant_id=? AND i.id=?
ON CONFLICT (code) DO UPDATE SET name=EXCLUDED.name, auth_type=EXCLUDED.auth_type,
    capabilities=EXCLUDED.capabilities, status=EXCLUDED.status`, integration.PlatformCode(id), tenant, id))
}
