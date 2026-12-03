package bootstrap

import (
	"context"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/modules/billing"
)

func (s *billingStore) InsertCode(ctx context.Context, c *billing.Code) error {
	if !db.InTransaction(ctx) {
		return billing.Unavailable()
	}
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	return billingDBError(q.Table("recharge_code").Create(c).Error)
}

func (s *billingStore) ListCodes(ctx context.Context, tenantID int64, status string, at time.Time, limit, offset int) ([]billing.CodeSummary, int64, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var rows []struct {
		billing.CodeSummary
		Total   int64
		HasCode bool
	}
	// Count and page share one snapshot. The outer join preserves the total on empty pages.
	err := q.Raw(`WITH matching AS NOT MATERIALIZED (
		SELECT id, amount_cents, currency, created_at, expires_at, used_at, used_by_app_id,
			CASE WHEN status = 'unused' AND expires_at <= ? THEN 'expired' ELSE status END AS status
		FROM recharge_code WHERE tenant_id = ?
	), filtered AS NOT MATERIALIZED (
		SELECT * FROM matching WHERE (? = '' OR status = ?)
	)
	SELECT page.*, tally.total, page.id IS NOT NULL AS has_code
	FROM (SELECT count(*) AS total FROM filtered) AS tally
	LEFT JOIN (
		SELECT * FROM filtered ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?
	) AS page ON true
	ORDER BY page.created_at DESC, page.id DESC`, at, tenantID, status, status, limit, offset).Scan(&rows).Error
	if err != nil {
		return nil, 0, billingDBError(err)
	}
	list := make([]billing.CodeSummary, 0, len(rows))
	var total int64
	for _, row := range rows {
		total = row.Total
		if row.HasCode {
			code := row.CodeSummary
			code.CreatedAt = code.CreatedAt.UTC()
			if code.ExpiresAt != nil {
				utc := code.ExpiresAt.UTC()
				code.ExpiresAt = &utc
			}
			if code.UsedAt != nil {
				utc := code.UsedAt.UTC()
				code.UsedAt = &utc
			}
			list = append(list, code)
		}
	}
	return list, total, nil
}

func (s *billingStore) UseCode(ctx context.Context, tenant int64, app, hash string, at time.Time) (billing.Code, error) {
	if !db.InTransaction(ctx) {
		return billing.Code{}, billing.Unavailable()
	}
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var out billing.Code
	result := q.Raw(`UPDATE recharge_code SET status='used',used_by_app_id=?,used_at=?
		WHERE tenant_id=? AND code_hash=? AND status='unused' AND (expires_at IS NULL OR expires_at>?)
		RETURNING id,tenant_id,code_hash,amount_cents,currency,status,used_by_app_id,used_at,expires_at,created_by,created_at`, app, at, tenant, hash, at).Scan(&out)
	if result.Error != nil {
		return out, billing.Unavailable()
	}
	if result.RowsAffected != 1 {
		return out, billing.InvalidCode()
	}
	return out, nil
}
