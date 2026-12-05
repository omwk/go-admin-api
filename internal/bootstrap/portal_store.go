package bootstrap

import (
	"context"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/portal"
	"gorm.io/gorm"
)

type portalStore struct{ database *db.DB }

func (s *portalStore) Transaction(ctx context.Context, fn func(context.Context) error) error {
	return s.database.Transaction(ctx, fn)
}

func (s *portalStore) Account(ctx context.Context, actor portal.Actor, wallet billing.Wallet) (portal.Account, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var out portal.Account
	now := time.Now().UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	err := q.Table("billing_account a").Select(`a.id AS account_id,a.name,a.currency,a.status,
		w.balance_cents,w.frozen_cents,coalesce((SELECT sum(cs.spent_cents) FROM client_spend cs
			JOIN api_client c ON c.tenant_id=cs.tenant_id AND c.id=cs.client_id
			WHERE c.tenant_id=a.tenant_id AND c.owner_user_id=a.owner_user_id AND cs.day>=? AND cs.day<?),0) AS month_spent_cents,
		(SELECT count(*) FROM api_client c WHERE c.tenant_id=a.tenant_id AND c.owner_user_id=a.owner_user_id) AS key_count`, month, month.AddDate(0, 1, 0)).
		Joins("JOIN wallet w ON w.tenant_id=a.tenant_id AND w.account_id=a.id").
		Where("a.tenant_id=? AND a.owner_user_id=? AND a.id=?", actor.TenantID, actor.UserID, wallet.AccountID).Take(&out).Error
	return out, billingDBError(err)
}

func (s *portalStore) WalletTxns(ctx context.Context, actor portal.Actor, page, size int) (portal.TxnPage, error) {
	out := portal.TxnPage{List: []portal.WalletTxn{}, Page: page, PageSize: size}
	err := s.database.Transaction(ctx, func(tx context.Context) error {
		q, cancel := s.database.WithContext(tx)
		defer cancel()
		if err := q.Exec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY").Error; err != nil {
			return billingDBError(err)
		}
		base := q.Table("wallet_txn t").Joins("JOIN wallet w ON w.tenant_id=t.tenant_id AND w.id=t.wallet_id").
			Joins("JOIN billing_account a ON a.tenant_id=w.tenant_id AND a.id=w.account_id").
			Where("a.tenant_id=? AND a.owner_user_id=?", actor.TenantID, actor.UserID)
		if err := base.Count(&out.Total).Error; err != nil {
			return billingDBError(err)
		}
		return billingDBError(base.Select(`t.type,t.amount_cents,t.balance_after_cents,coalesce(t.call_id,'') AS call_id,t.occurred_at,
			coalesce(h.app_id,'') AS app_id`).
			Joins("LEFT JOIN call_charge h ON h.tenant_id=t.tenant_id AND h.call_id=t.call_id").
			Order("t.occurred_at DESC,t.id DESC").Offset((page - 1) * size).Limit(size).Find(&out.List).Error)
	})
	for index := range out.List {
		out.List[index].OccurredAt = out.List[index].OccurredAt.UTC()
	}
	return out, err
}

func (s *portalStore) ListKeys(ctx context.Context, actor portal.Actor, now time.Time) ([]portal.ListedKey, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	out := []portal.ListedKey{}
	if err := portalKeysQuery(q, actor, now).Order("c.id DESC").Find(&out).Error; err != nil {
		return nil, gatewayDBError(err)
	}
	if len(out) == 0 {
		return out, nil
	}
	if err := loadPortalKeySecrets(q, actor, out); err != nil {
		return nil, err
	}
	return out, nil
}

func loadPortalKeySecrets(q *gorm.DB, actor portal.Actor, keys []portal.ListedKey) error {
	byID := make(map[int64]*portal.ListedKey, len(keys))
	for i := range keys {
		key := &keys[i]
		normalizePortalKeyTimes(&key.Key)
		key.Secrets = []portal.KeySecret{}
		byID[key.ID] = key
	}
	var rows []struct {
		ClientID int64
		portal.KeySecret
	}
	err := q.Table("api_client_secret s").Select("s.client_id,s.id,s.secret_prefix AS prefix,s.status,s.expires_at,s.last_used_at").
		Joins("JOIN api_client c ON c.tenant_id=s.tenant_id AND c.id=s.client_id").
		Where("c.tenant_id=? AND c.owner_user_id=?", actor.TenantID, actor.UserID).
		Order("s.client_id,(s.status='active') DESC,s.created_at DESC,s.id DESC").Find(&rows).Error
	if err != nil {
		return gatewayDBError(err)
	}
	for _, row := range rows {
		if key := byID[row.ClientID]; key != nil {
			secret := row.KeySecret
			secret.ExpiresAt = portalTimeUTC(secret.ExpiresAt)
			secret.LastUsedAt = portalTimeUTC(secret.LastUsedAt)
			key.Secrets = append(key.Secrets, secret)
		}
	}
	return nil
}

func (s *portalStore) Key(ctx context.Context, actor portal.Actor, id int64, now time.Time) (portal.Key, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var out portal.Key
	err := portalKeysQuery(q, actor, now).Where("c.id=?", id).Take(&out).Error
	normalizePortalKeyTimes(&out)
	return out, gatewayDBError(err)
}

func normalizePortalKeyTimes(key *portal.Key) {
	key.CreatedAt = key.CreatedAt.UTC()
	key.LastUsedAt = portalTimeUTC(key.LastUsedAt)
}

func portalTimeUTC(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	at := value.UTC()
	return &at
}

func portalKeysQuery(q *gorm.DB, actor portal.Actor, now time.Time) *gorm.DB {
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return q.Table("api_client c").Select(`c.id,c.app_id,c.name,c.status,c.spend_limit_daily_cents,c.spend_limit_monthly_cents,
		coalesce((SELECT sum(cs.spent_cents) FROM client_spend cs WHERE cs.tenant_id=c.tenant_id AND cs.client_id=c.id AND cs.day>=? AND cs.day<?),0) AS month_spent_cents,
		c.last_used_at,c.created_at`, month, month.AddDate(0, 1, 0)).
		Where("c.tenant_id=? AND c.owner_user_id=?", actor.TenantID, actor.UserID)
}

var _ portal.Store = (*portalStore)(nil)
