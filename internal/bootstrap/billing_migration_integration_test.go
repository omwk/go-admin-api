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

func TestBillingAccountWalletCleanupMigrationIntegration(t *testing.T) {
	// BE-IDN-060 §2 #1-2: legacy wallets and their ledger rows are removed, account wallets remain.
	f := newBillingFixture(t, 0)
	latest := latestBootstrapMigration(t)
	state, err := f.database.Migrate(f.ctx, "down")
	require.NoError(t, err)
	require.EqualValues(t, latest-1, state.Version)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()

	createLegacyWallet := func(app, status string, balance int64) int64 {
		var id int64
		err := q.Raw(`INSERT INTO wallet(tenant_id,app_id,currency,balance_cents,frozen_cents,version,status)
			VALUES(1,?,'CNY',?,0,2,?) RETURNING id`, app, balance, status).Row().Scan(&id)
		require.NoError(t, err)
		day := billingUTCDay(f.now)
		err = q.Exec(`INSERT INTO wallet_txn(tenant_id,wallet_id,type,amount_cents,balance_delta_cents,frozen_delta_cents,balance_after_cents,frozen_after_cents,version_after,call_id,idempotency_key,request_hash,actor_id,note,occurred_at,biz_type,biz_id,service_date)
			VALUES(1,?,'topup',?,?,0,?,0,2,'',?, ?,0,'',?,'funding','',?)`, id, balance, balance, balance, "migration-topup-"+app, strings.Repeat("a", 64), f.now, day).Error
		require.NoError(t, err)
		return id
	}
	closedWallet := createLegacyWallet(f.client.AppID, "closed", 11)
	noAccountWallet := createLegacyWallet(ulid.Make().String(), "active", 13)
	var legacyWalletsBefore int64
	require.NoError(t, q.Table("wallet").Where("status='closed' OR account_id IS NULL").Count(&legacyWalletsBefore).Error)
	require.EqualValues(t, 2, legacyWalletsBefore)
	var legacyTxnsBefore int64
	require.NoError(t, q.Table("wallet_txn").Where("wallet_id IN (?,?)", closedWallet, noAccountWallet).Count(&legacyTxnsBefore).Error)
	require.EqualValues(t, 2, legacyTxnsBefore)
	t.Logf("before migration: legacy wallets=%d, associated wallet_txn=%d", legacyWalletsBefore, legacyTxnsBefore)

	state, err = f.database.Migrate(f.ctx, "up")
	require.NoError(t, err)
	require.EqualValues(t, latest, state.Version)
	var columns struct {
		AppIDNullable string
		AccountIDNull string
	}
	require.NoError(t, q.Raw(`SELECT
		coalesce((SELECT is_nullable FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='wallet' AND column_name='app_id'),'ABSENT') app_id_nullable,
		(SELECT is_nullable FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='wallet' AND column_name='account_id') account_id_null`).Scan(&columns).Error)
	require.Equal(t, "ABSENT", columns.AppIDNullable)
	require.Equal(t, "NO", columns.AccountIDNull)
	var walletSchema string
	require.NoError(t, q.Raw(`SELECT string_agg(column_name||' '||data_type||' nullable='||is_nullable, ', ' ORDER BY ordinal_position)
		FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='wallet'`).Scan(&walletSchema).Error)
	var uniqueConstraint int64
	require.NoError(t, q.Raw("SELECT count(*) FROM pg_constraint WHERE conrelid='wallet'::regclass AND conname='wallet_account_unique' AND contype='u'").Scan(&uniqueConstraint).Error)
	require.EqualValues(t, 1, uniqueConstraint)
	var walletTxnAppID int64
	require.NoError(t, q.Table("information_schema.columns").Where("table_schema=current_schema() AND table_name='wallet_txn' AND column_name='app_id'").Count(&walletTxnAppID).Error)
	require.Zero(t, walletTxnAppID)
	var walletCounts struct{ Closed, NoAccount, LegacyTxn int64 }
	require.NoError(t, q.Raw(`SELECT
		(SELECT count(*) FROM wallet WHERE status='closed') closed,
		(SELECT count(*) FROM wallet WHERE account_id IS NULL) no_account,
		(SELECT count(*) FROM wallet_txn WHERE wallet_id IN (?,?)) legacy_txn`, closedWallet, noAccountWallet).Scan(&walletCounts).Error)
	require.Zero(t, walletCounts.Closed)
	require.Zero(t, walletCounts.NoAccount)
	require.Zero(t, walletCounts.LegacyTxn)
	var accountWallet billing.Wallet
	require.NoError(t, q.Table("wallet w").Select(billingWalletColumns).Where("w.id=?", f.wallet.ID).Take(&accountWallet).Error)
	require.Equal(t, f.wallet.AccountID, accountWallet.AccountID)
	controls, err := (&billingReconcileStore{database: f.database}).Controls(f.ctx, billing.ReconcileRun{TenantID: 1})
	require.NoError(t, err)
	require.Empty(t, controls)
	t.Logf("wallet schema: %s; wallet_account_unique=%d; after migration closed=%d, account_id NULL=%d, deleted wallet_txn=%d; reconciliation differences=%d", walletSchema, uniqueConstraint, walletCounts.Closed, walletCounts.NoAccount, walletCounts.LegacyTxn, len(controls))
}

func TestBillingAccountWalletCleanupMigrationIntegrationRejectsUnexpectedApp(t *testing.T) {
	f := newBillingFixture(t, 0)
	latest := latestBootstrapMigration(t)
	state, err := f.database.Migrate(f.ctx, "down")
	require.NoError(t, err)
	require.EqualValues(t, latest-1, state.Version)
	q, cancel := f.database.WithContext(f.ctx)
	defer cancel()
	require.NoError(t, q.Table("wallet").Where("id=?", f.wallet.ID).Update("app_id", "unexpected-attribution").Error)
	_, err = f.database.Migrate(f.ctx, "up")
	require.Error(t, err)
	require.Contains(t, err.Error(), "account wallet contains legacy app attribution")
}
