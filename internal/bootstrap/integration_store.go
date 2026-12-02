package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/omwk/go-admin-api/internal/kernel/audit"
	"github.com/omwk/go-admin-api/internal/kernel/db"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type integrationStore struct{ database *db.DB }

type integrationRow struct {
	ID             int64     `gorm:"column:id"`
	TenantID       int64     `gorm:"column:tenant_id"`
	Name           string    `gorm:"column:name"`
	BaseURL        string    `gorm:"column:base_url"`
	Headers        []byte    `gorm:"column:headers"`
	AuthType       string    `gorm:"column:auth_type"`
	AuthCipher     []byte    `gorm:"column:auth_config_enc"`
	AuthNonce      []byte    `gorm:"column:auth_nonce"`
	AuthKeyVersion int       `gorm:"column:auth_key_version"`
	TimeoutMS      int       `gorm:"column:timeout_ms"`
	RetryMax       int       `gorm:"column:retry_max"`
	QPSLimit       int       `gorm:"column:qps_limit"`
	Status         string    `gorm:"column:status"`
	CreatedBy      int64     `gorm:"column:created_by"`
	CreatedAt      time.Time `gorm:"column:created_at"`
	UpdatedAt      time.Time `gorm:"column:updated_at"`
}

const integrationColumns = "id,tenant_id,name,base_url,headers,auth_type,auth_config_enc,auth_nonce,auth_key_version,timeout_ms,retry_max,qps_limit,status,created_by,created_at,updated_at"

func (s *integrationStore) Transaction(ctx context.Context, fn func(context.Context) error) error {
	return s.database.Transaction(ctx, fn)
}

func (s *integrationStore) List(ctx context.Context, tenantID int64, page, pageSize int) ([]integration.Definition, int64, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	base := q.Table("integration").Where("tenant_id=? AND status<>'deleted'", tenantID)
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, integrationDBError(err)
	}
	var rows []integrationRow
	err := base.Select(integrationColumns).Order("created_at DESC, id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error
	if err != nil {
		return nil, 0, integrationDBError(err)
	}
	return integrationDefinitions(rows), total, nil
}

func (s *integrationStore) Get(ctx context.Context, tenantID, id int64) (integration.Definition, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var row integrationRow
	err := q.Table("integration").Select(integrationColumns).Where("tenant_id=? AND id=? AND status<>'deleted'", tenantID, id).Take(&row).Error
	return integrationDefinition(row), integrationDBError(err)
}

func (s *integrationStore) Lock(ctx context.Context, tenantID, id int64) (integration.Definition, error) {
	if !db.InTransaction(ctx) {
		return integration.Definition{}, integration.ErrUnavailable()
	}
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var row integrationRow
	err := q.Table("integration").Select(integrationColumns).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id=? AND id=? AND status<>'deleted'", tenantID, id).Take(&row).Error
	return integrationDefinition(row), integrationDBError(err)
}

func (s *integrationStore) Create(ctx context.Context, definition *integration.Definition) error {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	headers, err := json.Marshal(definition.Headers)
	if err != nil {
		return integration.ErrInvalid()
	}
	row := integrationRow{TenantID: definition.TenantID, Name: definition.Name, BaseURL: definition.BaseURL, Headers: headers, AuthType: definition.AuthType,
		TimeoutMS: definition.TimeoutMS, RetryMax: definition.RetryMax, QPSLimit: definition.QPSLimit, Status: definition.Status, CreatedBy: definition.CreatedBy}
	if err := q.Table("integration").Create(&row).Error; err != nil {
		return integrationDBError(err)
	}
	*definition = integrationDefinition(row)
	return nil
}

func (s *integrationStore) Update(ctx context.Context, tenantID, id int64, input integration.Input) (integration.Definition, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	headers, err := json.Marshal(input.Headers)
	if err != nil {
		return integration.Definition{}, integration.ErrInvalid()
	}
	result := q.Table("integration").Where("tenant_id=? AND id=? AND status<>'deleted'", tenantID, id).Updates(map[string]any{
		"name": input.Name, "base_url": input.BaseURL, "auth_type": input.AuthType, "timeout_ms": input.TimeoutMS,
		"headers":   headers,
		"retry_max": input.RetryMax, "qps_limit": input.QPSLimit, "status": input.Status, "updated_at": gorm.Expr("now()"),
	})
	if err := integrationMutationError(result); err != nil {
		return integration.Definition{}, err
	}
	return s.Get(ctx, tenantID, id)
}

func (s *integrationStore) SetCredentials(ctx context.Context, tenantID, id int64, authType string, cipher, nonce []byte, version int) (integration.Definition, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	result := q.Table("integration").Where("tenant_id=? AND id=? AND status<>'deleted'", tenantID, id).Updates(map[string]any{
		"auth_type": authType, "auth_config_enc": cipher, "auth_nonce": nonce, "auth_key_version": version, "updated_at": gorm.Expr("now()"),
	})
	if err := integrationMutationError(result); err != nil {
		return integration.Definition{}, err
	}
	return s.Get(ctx, tenantID, id)
}

func (s *integrationStore) SoftDelete(ctx context.Context, tenantID, id int64) error {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	result := q.Table("integration").Where("tenant_id=? AND id=? AND status<>'deleted'", tenantID, id).Updates(map[string]any{"status": "deleted", "updated_at": gorm.Expr("now()")})
	return integrationMutationError(result)
}

func (s *integrationStore) HasActiveEndpoints(ctx context.Context, tenantID, id int64) (bool, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var count int64
	err := q.Table("integration_endpoint").Where("tenant_id=? AND integration_id=? AND status<>'deleted'", tenantID, id).Count(&count).Error
	return count > 0, integrationDBError(err)
}

func (s *integrationStore) RecordReveal(ctx context.Context, event audit.Event, dailyLimit int) error {
	if !db.InTransaction(ctx) {
		return integrationUnavailable()
	}
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	if err := q.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "integration:credential:reveal:"+strconv.FormatInt(event.TenantID, 10)).Error; err != nil {
		return integrationDBError(err)
	}
	const dayStart = "(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')"
	var count int64
	err := q.Table("audit_log").Where("tenant_id=? AND action=? AND result='success'", event.TenantID, event.Action).
		Where("created_at >= " + dayStart + " AND created_at < " + dayStart + " + interval '24 hours'").Count(&count).Error
	if err != nil {
		return integrationDBError(err)
	}
	if count >= int64(dailyLimit) {
		return errs.New(errs.ErrTooManyRequests, http.StatusTooManyRequests, "已达到今日凭据查看次数上限")
	}
	return s.Audit(ctx, event)
}

func (s *integrationStore) Audit(ctx context.Context, event audit.Event) error {
	if err := RecordAudit(ctx, s.database, event); err != nil {
		return integrationUnavailable()
	}
	return nil
}

func integrationDefinitions(rows []integrationRow) []integration.Definition {
	definitions := make([]integration.Definition, len(rows))
	for i, row := range rows {
		definitions[i] = integrationDefinition(row)
	}
	return definitions
}

func integrationDefinition(row integrationRow) integration.Definition {
	var headers map[string]string
	if len(row.Headers) > 0 && json.Unmarshal(row.Headers, &headers) != nil {
		headers = map[string]string{}
	}
	return integration.Definition{ID: row.ID, TenantID: row.TenantID, Name: row.Name, BaseURL: row.BaseURL, AuthType: row.AuthType,
		Headers:    headers,
		AuthCipher: row.AuthCipher, AuthNonce: row.AuthNonce, AuthKeyVersion: row.AuthKeyVersion, TimeoutMS: row.TimeoutMS,
		RetryMax: row.RetryMax, QPSLimit: row.QPSLimit, Status: row.Status, CreatedBy: row.CreatedBy,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func integrationMutationError(result *gorm.DB) error {
	if result.Error != nil {
		return integrationDBError(result.Error)
	}
	if result.RowsAffected != 1 {
		return integration.ErrNotFound()
	}
	return nil
}

func integrationDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return integration.ErrNotFound()
	}
	var postgres *pgconn.PgError
	if errors.As(err, &postgres) {
		switch postgres.Code {
		case "23505":
			return integration.ErrConflict()
		case "23514":
			return integration.ErrInvalid()
		}
	}
	return integrationUnavailable()
}

func integrationUnavailable() error { return errs.New(10002, 503, "服务暂不可用") }

var _ integration.Store = (*integrationStore)(nil)
