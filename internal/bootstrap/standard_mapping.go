package bootstrap

import (
	"context"

	"github.com/omwk/go-admin-api/internal/modules/connector"
	"github.com/omwk/go-admin-api/internal/modules/ingestion"
	shopmodel "github.com/omwk/go-admin-api/internal/modules/shop/model"
	"gorm.io/gorm"
)

const standardOrderMapping = `{
  "schema_version": 1,
  "resource": "order",
  "key_field": "external_order_id",
  "status_tables": {},
  "fields": [
    {"target":"external_order_id","source":"$.external_order_id","required":true},
    {"target":"order_no","source":"$.order_no"},
    {"target":"lifecycle_status","source":"$.lifecycle_status","required":true},
    {"target":"fulfillment_status","source":"$.fulfillment_status","required":true},
    {"target":"payment_status","source":"$.payment_status","required":true},
    {"target":"after_sales_status","source":"$.after_sales_status","required":true},
    {"target":"cancel_status","source":"$.cancel_status","required":true},
    {"target":"platform_status","source":"$.platform_status"},
    {"target":"currency","source":"$.currency","required":true},
    {"target":"goods_amount_cents","source":"$.goods_amount_cents","required":true},
    {"target":"shipping_fee_cents","source":"$.shipping_fee_cents","required":true},
    {"target":"discount_cents","source":"$.discount_cents","required":true},
    {"target":"total_amount_cents","source":"$.total_amount_cents","required":true},
    {"target":"paid_amount_cents","source":"$.paid_amount_cents","required":true},
    {"target":"refunded_amount_cents","source":"$.refunded_amount_cents","required":true},
    {"target":"payment_settled","source":"$.payment_settled","required":true},
    {"target":"placed_at","source":"$.placed_at"},
    {"target":"items_complete","source":"$.items_complete","required":true},
    {"target":"items_has_more","source":"$.items_has_more","required":true},
    {"target":"items_expected_count","source":"$.items_expected_count","required":true},
    {"target":"items_empty_confirmed","source":"$.items_empty_confirmed"},
    {"target":"allocation_source","source":"$.allocation_source","required":true}
  ],
  "collections": [{
    "target":"items","source":"$.items","key_field":"external_item_id",
    "fields":[
      {"target":"external_item_id","source":"$.external_item_id","required":true},
      {"target":"title","source":"$.title"},
      {"target":"currency","source":"$.currency","required":true},
      {"target":"price_cents","source":"$.price_cents","required":true},
      {"target":"qty","source":"$.qty","required":true},
      {"target":"discount_cents","source":"$.discount_cents","required":true},
      {"target":"amount_cents","source":"$.amount_cents","required":true},
      {"target":"order_discount_cents","source":"$.order_discount_cents","required":true},
      {"target":"refund_status","source":"$.refund_status","required":true}
    ]
  }]
}`

func (s *shopStore) ensureStandardOrderSync(ctx context.Context, row *shopmodel.Shop) error {
	q, cancel := s.raw(ctx)
	defer cancel()
	var eligible bool
	err := q.Raw(`SELECT EXISTS (
		SELECT 1 FROM platform p
		JOIN integration i ON p.code = ? || i.id AND i.tenant_id = ? AND i.status <> 'deleted'
		JOIN integration_endpoint e ON e.integration_id = i.id AND e.tenant_id = i.tenant_id
		WHERE p.id = ? AND e.resource = 'order' AND e.status = 'active'
	)`, connector.IntegrationPrefix, row.TenantID, row.PlatformID).Scan(&eligible).Error
	if err != nil || !eligible {
		return err
	}
	if err := ensureStandardOrderMapping(q, row.TenantID, row.PlatformID); err != nil {
		return err
	}
	return q.Exec(`INSERT INTO sync_job (tenant_id, shop_id, resource_type, cron, enabled, options)
		VALUES (?, ?, 'order', '*/30 * * * *', false, '{"page_size":50}'::jsonb)
		ON CONFLICT (tenant_id, shop_id, resource_type) DO NOTHING`, row.TenantID, row.ID).Error
}

func ensureStandardOrderMapping(q *gorm.DB, tenantID, platformID int64) error {
	compiled, err := ingestion.Compile([]byte(standardOrderMapping))
	if err != nil {
		return err
	}
	var version struct{ ID, ProfileID int64 }
	err = q.Raw(`WITH profile AS (
		INSERT INTO mapping_profile (tenant_id, platform_id, resource_type, name, status)
		VALUES (?, ?, 'order', '标准订单', 'active')
		ON CONFLICT (tenant_id, platform_id, resource_type) DO NOTHING
		RETURNING id, tenant_id
	)
		INSERT INTO mapping_version (tenant_id, profile_id, version_no, status, spec, checksum, published_at)
		SELECT tenant_id, id, 1, 'published', ?::jsonb, ?, now() FROM profile
	RETURNING id, profile_id`, tenantID, platformID, standardOrderMapping, compiled.Checksum).Scan(&version).Error
	if err != nil || version.ID == 0 {
		return err
	}
	return syncChanged(q.Table("mapping_profile").Where("id=? AND tenant_id=?", version.ProfileID, tenantID).
		Update("active_version_id", version.ID))
}
