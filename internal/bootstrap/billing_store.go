package bootstrap

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/audit"
	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/modules/billing"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type billingStore struct{ database *db.DB }

const billingWalletColumns = "w.id,w.tenant_id,w.account_id,w.currency,w.balance_cents,w.frozen_cents,w.version,w.status,w.updated_at"
const billingTxnColumns = "id,tenant_id,wallet_id,type,amount_cents,balance_delta_cents,frozen_delta_cents,balance_after_cents,frozen_after_cents,version_after,call_id,idempotency_key,request_hash,actor_id,note,occurred_at,biz_type,biz_id,service_date"

func (s *billingStore) Transaction(ctx context.Context, fn func(context.Context) error) error {
	return s.database.Transaction(ctx, fn)
}

func (s *billingStore) OpenWallet(ctx context.Context, a billing.Actor, app string, at time.Time) (billing.Wallet, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var count int64
	if err := q.Table("api_client").Where("tenant_id=? AND owner_user_id=? AND app_id=? AND status='active'", a.TenantID, a.UserID, app).Count(&count).Error; err != nil {
		return billing.Wallet{}, billing.Unavailable()
	}
	if count != 1 {
		return billing.Wallet{}, billing.Missing()
	}
	return ensureBillingAccountWallet(q, a.TenantID, a.UserID, at)
}

func (s *billingStore) OpenAccount(ctx context.Context, a billing.Actor, owner int64, at time.Time) (billing.Wallet, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var count int64
	if err := q.Table("sys_user").Where("tenant_id=? AND id=? AND status='active' AND deleted_at IS NULL", a.TenantID, owner).Count(&count).Error; err != nil {
		return billing.Wallet{}, billing.Unavailable()
	}
	if count != 1 {
		return billing.Wallet{}, billing.Missing()
	}
	return ensureBillingAccountWallet(q, a.TenantID, owner, at)
}

func ensureBillingAccountWallet(q *gorm.DB, tenant, owner int64, at time.Time) (billing.Wallet, error) {
	if err := q.Exec(`INSERT INTO billing_account(tenant_id,owner_user_id,name)
		SELECT tenant_id,id,username FROM sys_user WHERE tenant_id=? AND id=? AND status='active' AND deleted_at IS NULL
		ON CONFLICT(tenant_id,owner_user_id) DO NOTHING`, tenant, owner).Error; err != nil {
		return billing.Wallet{}, billing.Unavailable()
	}
	var account struct {
		ID     int64
		Status string
	}
	if err := q.Table("billing_account").Select("id,status").Where("tenant_id=? AND owner_user_id=?", tenant, owner).Take(&account).Error; err != nil {
		return billing.Wallet{}, billingDBError(err)
	}
	if account.Status != "active" {
		return billing.Wallet{}, billing.Inactive()
	}
	if err := q.Table("api_client").Where("tenant_id=? AND owner_user_id=? AND account_id IS NULL", tenant, owner).Update("account_id", account.ID).Error; err != nil {
		return billing.Wallet{}, billing.Unavailable()
	}
	if err := q.Table("wallet").Clauses(clause.OnConflict{DoNothing: true}).Create(map[string]any{
		"tenant_id": tenant, "account_id": account.ID, "currency": billing.Currency,
		"balance_cents": 0, "frozen_cents": 0, "version": 1, "status": "active", "updated_at": at,
	}).Error; err != nil {
		return billing.Wallet{}, billing.Unavailable()
	}
	var out billing.Wallet
	err := q.Table("wallet w").Select(billingWalletColumns).Where("w.tenant_id=? AND w.account_id=? AND w.currency=?", tenant, account.ID, billing.Currency).Take(&out).Error
	return out, billingDBError(err)
}

func (s *billingStore) OwnedWallet(ctx context.Context, a billing.Actor, id int64) (billing.Wallet, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var out billing.Wallet
	query := ownedWalletQuery(q, a)
	if a.AllWallets {
		query = q.Table("wallet w").Where("w.tenant_id=?", a.TenantID)
	}
	err := query.Select(billingWalletColumns).Where("w.id=?", id).Take(&out).Error
	return out, billingDBError(err)
}

func (s *billingStore) AccountWalletForOwner(ctx context.Context, a billing.Actor) (billing.Wallet, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var out billing.Wallet
	err := ownedWalletQuery(q, a).Select(billingWalletColumns).Where("w.currency=?", billing.Currency).Take(&out).Error
	return out, billingDBError(err)
}

func ownedWalletQuery(q *gorm.DB, a billing.Actor) *gorm.DB {
	return q.Table("wallet w").Joins("JOIN billing_account a ON a.tenant_id=w.tenant_id AND a.id=w.account_id").Where("w.tenant_id=? AND a.owner_user_id=?", a.TenantID, a.UserID)
}

func (s *billingStore) WalletAccountID(ctx context.Context, tenant int64, app string) (int64, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var row struct{ AccountID int64 }
	err := q.Table("api_client").Select("coalesce(account_id,0) account_id").
		Where("tenant_id=? AND app_id=?", tenant, app).Take(&row).Error
	if err != nil {
		return 0, billingDBError(err)
	}
	if row.AccountID <= 0 {
		return 0, billing.Missing()
	}
	return row.AccountID, nil
}

func (s *billingStore) WalletByAccount(ctx context.Context, tenant, accountID int64) (billing.Wallet, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var out billing.Wallet
	err := q.Table("wallet w").Select(billingWalletColumns).
		Where("w.tenant_id=? AND w.account_id=? AND w.currency=?", tenant, accountID, billing.Currency).Take(&out).Error
	return out, billingDBError(err)
}

func (s *billingStore) Wallets(ctx context.Context, a billing.Actor) ([]billing.Wallet, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	out := []billing.Wallet{}
	err := ownedWalletQuery(q, a).Select(billingWalletColumns).Order("w.id DESC").Limit(100).Find(&out).Error
	return out, billingDBError(err)
}

func (s *billingStore) AccountWallets(ctx context.Context, a billing.Actor) ([]billing.AccountWallet, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	out := []billing.AccountWallet{}
	err := q.Table("wallet w").Select("w.id,w.account_id,a.owner_user_id,coalesce(u.nickname,u.username) owner_name,w.currency,w.balance_cents,w.frozen_cents,w.status,w.updated_at").
		Joins("JOIN billing_account a ON a.tenant_id=w.tenant_id AND a.id=w.account_id").
		Joins("JOIN sys_user u ON u.tenant_id=a.tenant_id AND u.id=a.owner_user_id").
		Where("w.tenant_id=?", a.TenantID).Order("w.id DESC").Limit(100).Find(&out).Error
	return out, billingDBError(err)
}

func (s *billingStore) Txns(ctx context.Context, a billing.Actor, id int64) ([]billing.Txn, error) {
	if _, err := s.OwnedWallet(ctx, a, id); err != nil {
		return nil, err
	}
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	out := []billing.Txn{}
	err := q.Table("wallet_txn").Select(billingTxnColumns).Where("tenant_id=? AND wallet_id=?", a.TenantID, id).Order("occurred_at DESC,id DESC").Limit(100).Find(&out).Error
	return out, billingDBError(err)
}

func (s *billingStore) AuditCredit(ctx context.Context, a billing.Actor, before, after billing.Wallet, action string) error {
	if after.Replayed {
		return nil
	}
	return RecordAudit(ctx, s.database, audit.Event{TenantID: a.TenantID, ActorType: "user", ActorID: &a.UserID, Action: action, ResourceType: "wallet", ResourceID: strconv.FormatInt(after.ID, 10), Before: balanceAudit(before), After: balanceAudit(after), Result: "success"})
}

func balanceAudit(w billing.Wallet) map[string]any {
	return map[string]any{"balance_cents": w.BalanceCents, "frozen_cents": w.FrozenCents, "currency": w.Currency}
}

func billingDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return billing.Missing()
	}
	return billing.Unavailable()
}

var _ billing.Store = (*billingStore)(nil)
