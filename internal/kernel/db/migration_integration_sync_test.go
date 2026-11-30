package db

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigrateIntegrationSyncBearersSurviveRollback(t *testing.T) {
	database, ctx := isolatedDB(t, false)
	version := func(command string, expected uint) {
		t.Helper()
		state, err := database.Migrate(ctx, command)
		require.NoError(t, err)
		require.Equal(t, MigrationVersion{Version: expected}, state)
	}
	upTo44 := func() {
		t.Helper()
		state, err := database.Migrate(ctx, "up")
		require.NoError(t, err)
		require.Equal(t, MigrationVersion{Version: latestMigration(t)}, state)
		for state.Version > 44 {
			before := state.Version
			state, err = database.Migrate(ctx, "down")
			require.NoError(t, err)
			require.False(t, state.Dirty)
			require.Less(t, state.Version, before)
		}
		require.Equal(t, MigrationVersion{Version: 44}, state)
	}
	upTo44()
	version("down", 43)
	q := database.handle.WithContext(ctx)
	var id int64
	require.NoError(t, q.Raw(`INSERT INTO integration (tenant_id,name,base_url,auth_type,created_by)
		VALUES (1,'existing integration','https://example.test','bearer',1) RETURNING id`).Scan(&id).Error)
	require.Positive(t, id)
	upTo44()
	type platform struct {
		ID       int64
		AuthType string
	}
	readPlatform := func() platform {
		t.Helper()
		var row platform
		require.NoError(t, q.Table("platform").Select("id,auth_type").Where("code=?", "integration:"+strconv.FormatInt(id, 10)).Take(&row).Error)
		return row
	}
	before := readPlatform()
	require.Equal(t, "bearer", before.AuthType)
	version("down", 43)
	require.Equal(t, platform{before.ID, "api_key"}, readPlatform())
	upTo44()
	require.Equal(t, before, readPlatform())
	t.Logf("44 → 43 → 44: platform ID %d retained; auth_type bearer → api_key → bearer", before.ID)
}
