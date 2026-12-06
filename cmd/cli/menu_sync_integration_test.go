package main

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/stretchr/testify/require"
)

func TestIdentityMenuCLIIntegrationTargetAndFailureContinuation(t *testing.T) {
	f := newSeedFixture(t)
	require.NoError(t, f.database.Exec(f.ctx, `INSERT INTO tenant (id, code, name, status) OVERRIDING SYSTEM VALUE VALUES
		(26,'menu-26','Target','active'), (27,'menu-27','Fails','active'),
		(28,'menu-28','After failure','active'), (29,'menu-29','Suspended','suspended')`))
	var out bytes.Buffer
	require.NoError(t, run(f.ctx, []string{"menu-sync", "--tenant", "26"}, &out))
	require.Contains(t, out.String(), fmt.Sprintf("tenant_id=26 menus_added=42 permissions_added=%d", len(permission.All())))
	require.Zero(t, cliTenantCount(t, f, "sys_menu", 28))

	require.NoError(t, f.database.Exec(f.ctx, "ALTER TABLE sys_menu ADD CHECK (tenant_id <> 27)"))
	out.Reset()
	err := run(f.ctx, []string{"menu-sync"}, &out)
	require.ErrorContains(t, err, "failed=1 failed_tenant_ids=27")
	require.Contains(t, out.String(), "tenant_id=26 menus_added=0 permissions_added=0")
	require.Contains(t, out.String(), "tenant_id=27 status=failed")
	require.Contains(t, out.String(), fmt.Sprintf("tenant_id=28 menus_added=42 permissions_added=%d", len(permission.All())))
	require.NotContains(t, out.String(), "tenant_id=29")
	require.Zero(t, cliTenantCount(t, f, "sys_permission", 27), "failed tenant transaction rolls back permissions")
	require.EqualValues(t, 42, cliTenantCount(t, f, "sys_menu", 28))
	require.Zero(t, cliTenantCount(t, f, "sys_menu", 29))
	t.Log("tenant 27 rolled back and was listed in the command error; tenant 28 still received the catalog")
}
