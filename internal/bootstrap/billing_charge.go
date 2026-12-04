package bootstrap

import (
	"context"

	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/modules/billing"
	"gorm.io/gorm/clause"
)

const billingChargeColumns = "call_id,tenant_id,wallet_id,app_id,currency,route_id,route_version,price_cents,units,pre_cents,state,actual_cents,created_at,deadline_at,finished_at,source,entitlement_id,reserved_units"

func (s *billingStore) Prepare(ctx context.Context, c *billing.Charge) error {
	if !db.InTransaction(ctx) {
		return billing.Unavailable()
	}
	c.Source = "pending"
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	result := q.Table("call_charge").Clauses(clause.OnConflict{DoNothing: true}).Create(c)
	if result.Error != nil {
		return billing.Unavailable()
	}
	if result.RowsAffected == 1 {
		return nil
	}
	old, err := s.Charge(ctx, c.TenantID, c.CallID)
	if err != nil {
		return err
	}
	if !billing.SameCharge(old, *c) || !old.CreatedAt.Equal(c.CreatedAt) || !old.DeadlineAt.Equal(c.DeadlineAt) {
		return billing.Mismatch()
	}
	return nil
}

func (s *billingStore) Charge(ctx context.Context, tenant int64, id string) (billing.Charge, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	if db.InTransaction(ctx) {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var out billing.Charge
	err := q.Table("call_charge").Select(billingChargeColumns).Where("tenant_id=? AND call_id=?", tenant, id).Take(&out).Error
	return out, billingDBError(err)
}

func (s *billingStore) EndCharge(ctx context.Context, c billing.Charge) error {
	if !db.InTransaction(ctx) {
		return billing.Unavailable()
	}
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	result := q.Table("call_charge").Where("tenant_id=? AND call_id=? AND state='reserved'", c.TenantID, c.CallID).Updates(map[string]any{"state": c.State, "actual_cents": c.ActualCents, "finished_at": c.FinishedAt})
	if result.Error != nil || result.RowsAffected != 1 {
		return billing.Unavailable()
	}
	if c.Source == "wallet" && c.State == "settled" && c.ActualCents > 0 {
		day := billingUTCDay(c.CreatedAt)
		spent := q.Exec(`INSERT INTO client_spend(client_id,tenant_id,day,spent_cents)
			SELECT id,tenant_id,?,? FROM api_client WHERE tenant_id=? AND app_id=?
			ON CONFLICT(client_id,day) DO UPDATE SET spent_cents=client_spend.spent_cents+EXCLUDED.spent_cents
			WHERE client_spend.spent_cents::numeric+EXCLUDED.spent_cents<=9223372036854775807`, day, c.ActualCents, c.TenantID, c.AppID)
		if spent.Error != nil || spent.RowsAffected != 1 {
			return billing.Unavailable()
		}
	}
	return nil
}
