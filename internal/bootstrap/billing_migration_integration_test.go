package bootstrap

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/oklog/ulid/v2"
	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/stretchr/testify/require"
)

func TestBillingMigrationIntegrationUpDownUp(t *testing.T) {
	database, ctx := isolatedIdentityDB(t)
	latest := latestBootstrapMigration(t)
	migrationAt(ctx, t, database, latest)
	state, err := database.Migrate(ctx, "down")
	require.NoError(t, err)
	require.EqualValues(t, latest-1, state.Version)
	state, err = database.Migrate(ctx, "up")
	require.NoError(t, err)
	require.EqualValues(t, latest, state.Version)
	t.Logf("latest migration %d -> down %d -> up %d; dirty=false", latest, latest-1, state.Version)

	state = migrationAt(ctx, t, database, 19)
	require.EqualValues(t, 19, state.Version)
	state, err = database.Migrate(ctx, "down")
	require.NoError(t, err)
	require.EqualValues(t, 18, state.Version)
	q, cancel := database.WithContext(ctx)
	defer cancel()
	var absent bool
	require.NoError(t, q.Raw("SELECT to_regclass('wallet') IS NULL AND to_regclass('wallet_txn') IS NULL AND to_regclass('call_charge') IS NULL AND to_regclass('recharge_code') IS NULL").Scan(&absent).Error)
	require.True(t, absent)
	state, err = database.Migrate(ctx, "up")
	require.NoError(t, err)
	require.EqualValues(t, latestBootstrapMigration(t), state.Version)
	require.False(t, state.Dirty)
	t.Log("migration 19 -> 18 -> 19; dirty=false")
}

func TestBillingMigrationIntegrationAppendOnlyAndNonnegative(t *testing.T) {
	f := newBillingFixture(t, 100)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	for _, sql := range []string{"UPDATE wallet_txn SET amount_cents=0", "DELETE FROM wallet_txn", "TRUNCATE wallet_txn"} {
		var pgErr *pgconn.PgError
		require.ErrorAs(t, q.Exec(sql).Error, &pgErr)
		require.Equal(t, "55000", pgErr.Code)
	}
	for _, sql := range []string{"UPDATE wallet SET balance_cents=-1", "UPDATE wallet SET frozen_cents=-1", "UPDATE wallet SET frozen_cents=101"} {
		var pgErr *pgconn.PgError
		require.ErrorAs(t, q.Exec(sql).Error, &pgErr)
		require.Equal(t, "23514", pgErr.Code)
	}
	f.assertFunds(t, 100, 0)
}

func TestBillingAccountWalletMigrationIntegrationMergeLegacyWallets(t *testing.T) {
	// BE-IDN-054 §3 #9-10: two legacy wallets merge without changing their ledger rows.
	f := newBillingFixture(t, 0)
	latest := latestBootstrapMigration(t)
	state, err := f.database.Migrate(f.ctx, "down")
	require.NoError(t, err)
	require.EqualValues(t, latest-1, state.Version)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	secondApp := ulid.Make().String()
	require.NoError(t, q.Exec("INSERT INTO api_client(tenant_id,app_id,name,owner_user_id) VALUES(1,?,?,?)", secondApp, "legacy second key", f.user.ID).Error)

	createLegacyWallet := func(app string, balance, frozen int64) int64 {
		var id int64
		err := q.Raw(`INSERT INTO wallet(tenant_id,app_id,currency,balance_cents,frozen_cents,version,status)
			VALUES(1,?,'CNY',?,?,3,'active') RETURNING id`, app, balance, frozen).Row().Scan(&id)
		require.NoError(t, err)
		day := billingUTCDay(f.now)
		callID := ulid.Make().String()
		hash := strings.Repeat("a", 64)
		err = q.Exec(`INSERT INTO wallet_txn(tenant_id,wallet_id,type,amount_cents,balance_delta_cents,frozen_delta_cents,balance_after_cents,frozen_after_cents,version_after,call_id,idempotency_key,request_hash,actor_id,note,occurred_at,biz_type,biz_id,service_date)
			VALUES(1,?,'topup',?,?,0,?,0,2,'','migration-topup-'||? ,?,0,'',?,'funding','',?)`, id, balance, balance, balance, app, hash, f.now, day).Error
		require.NoError(t, err)
		err = q.Exec(`INSERT INTO wallet_txn(tenant_id,wallet_id,type,amount_cents,balance_delta_cents,frozen_delta_cents,balance_after_cents,frozen_after_cents,version_after,call_id,idempotency_key,request_hash,actor_id,note,occurred_at,biz_type,biz_id,service_date)
			VALUES(1,?,'freeze',?,0,?,?,?,3,?,'migration-freeze-'||?, ?,0,'',?,'api_call','',?)`, id, frozen, frozen, balance, frozen, callID, app, hash, f.now, day).Error
		require.NoError(t, err)
		return id
	}
	firstWallet := createLegacyWallet(f.client.AppID, 100, 20)
	secondWallet := createLegacyWallet(secondApp, 300, 30)
	beforeSQL := `SELECT app_id,id,balance_cents,frozen_cents,status FROM wallet WHERE id IN (` + itoa(firstWallet) + "," + itoa(secondWallet) + ") ORDER BY id"
	var before []struct {
		AppID, Status                 string
		ID, BalanceCents, FrozenCents int64
	}
	require.NoError(t, q.Raw(beforeSQL).Scan(&before).Error)
	t.Logf("BEFORE SQL: %s; rows=%+v", beforeSQL, before)

	state, err = f.database.Migrate(f.ctx, "up")
	require.NoError(t, err)
	require.EqualValues(t, latest, state.Version)
	var accountID int64
	require.NoError(t, q.Table("api_client").Select("account_id").Where("tenant_id=? AND owner_user_id=?", 1, f.user.ID).Limit(1).Scan(&accountID).Error)
	var accountWallet struct {
		ID, BalanceCents, FrozenCents int64
		Status                        string
	}
	require.NoError(t, q.Table("wallet").Select("id,balance_cents,frozen_cents,status").Where("tenant_id=? AND account_id=?", 1, accountID).Take(&accountWallet).Error)
	require.EqualValues(t, 400, accountWallet.BalanceCents)
	require.EqualValues(t, 50, accountWallet.FrozenCents)
	require.Equal(t, "active", accountWallet.Status)
	var closed int64
	require.NoError(t, q.Table("wallet").Where("id IN (?,?) AND status='closed'", firstWallet, secondWallet).Count(&closed).Error)
	require.EqualValues(t, 2, closed)
	var oldLedgerRows int64
	require.NoError(t, q.Table("wallet_txn").Where("wallet_id IN (?,?)", firstWallet, secondWallet).Count(&oldLedgerRows).Error)
	require.EqualValues(t, 4, oldLedgerRows)
	afterSQL := `SELECT id,account_id,app_id,balance_cents,frozen_cents,status FROM wallet WHERE account_id=` + itoa(accountID) + " OR id IN (" + itoa(firstWallet) + "," + itoa(secondWallet) + ") ORDER BY id"
	var after []struct {
		ID, AccountID, BalanceCents, FrozenCents int64
		AppID, Status                            *string
	}
	require.NoError(t, q.Raw(afterSQL).Scan(&after).Error)
	t.Logf("AFTER SQL: %s; rows=%+v", afterSQL, after)
	controls, err := (&billingReconcileStore{database: f.database}).Controls(f.ctx, billing.ReconcileRun{TenantID: 1})
	require.NoError(t, err)
	require.Empty(t, controls)
	t.Log("account wallet balance 400 and frozen 50 match summed legacy ledger facts; reconciliation controls returned no differences")
}
