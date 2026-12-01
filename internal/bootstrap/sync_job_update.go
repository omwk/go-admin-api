package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/audit"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/kernel/idem"
	"github.com/omwk/go-admin-api/internal/modules/connector"
	identityscope "github.com/omwk/go-admin-api/internal/modules/identity/scope"
	"github.com/omwk/go-admin-api/internal/modules/sync/repo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *syncEngineStore) UpdateJob(ctx context.Context, id int64, update repo.JobUpdate, op *idem.Operation) (repo.JobView, error) {
	actor, err := identityscope.From(ctx)
	if err != nil {
		return repo.JobView{}, err
	}
	if op != nil && (op.TenantID != actor.Tenant || op.UserID != actor.User) {
		return repo.JobView{}, syncDenied()
	}
	var result repo.JobView
	err = s.database.Transaction(ctx, func(ctx context.Context) error {
		current, options, err := s.lockIntegrationOrderJob(ctx, id)
		if err != nil {
			return err
		}
		requests := newIdempotencyStore(s.database)
		if op != nil {
			claim, err := requests.Claim(ctx, *op)
			if err != nil {
				return err
			}
			if claim.Action == idem.Replay {
				return json.Unmarshal(claim.Result.Body, &result)
			}
		}
		if err := s.saveJobUpdate(ctx, actor, current, options, update); err != nil {
			return err
		}
		result, err = s.ReadJob(ctx, id)
		if err != nil || op == nil {
			return err
		}
		saved, err := idem.JSONResult(200, result)
		if err != nil {
			return err
		}
		_, err = requests.Complete(ctx, *op, saved)
		return err
	})
	if err != nil {
		return repo.JobView{}, err
	}
	return result, nil
}

func (s *syncEngineStore) lockIntegrationOrderJob(ctx context.Context, id int64) (repo.JobView, json.RawMessage, error) {
	q, cancel, err := s.humanQuery(ctx, "sync_job", "SyncAdmin.UpdateJob")
	if err != nil {
		return repo.JobView{}, nil, err
	}
	defer cancel()
	var row struct {
		repo.JobView `gorm:"embedded"`
		Options      json.RawMessage
	}
	err = q.Joins("JOIN platform p ON p.id=shop.platform_id").
		Select("x.id, x.enabled, x.cron, x.options").
		Where("x.id=? AND x.resource_type='order' AND p.code LIKE ?", id, connector.IntegrationPrefix+"%").
		Clauses(clause.Locking{Strength: "UPDATE", Table: clause.Table{Name: "x"}}).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = syncMissing()
	}
	return row.JobView, row.Options, err
}

func (s *syncEngineStore) saveJobUpdate(ctx context.Context, actor identityscope.Access, old repo.JobView, options json.RawMessage, in repo.JobUpdate) error {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	cron := old.Cron
	if in.Cron != nil {
		cron = *in.Cron
	}
	changes := map[string]any{"enabled": in.Enabled, "cron": cron, "updated_at": time.Now().UTC()}
	if in.Options != nil {
		replacement, err := replaceSyncJobOptions(options, in.Options)
		if err != nil {
			return err
		}
		changes["options"] = replacement
	}
	if err := syncChanged(q.Table("sync_job").Where("id=? AND tenant_id=?", old.ID, actor.Tenant).Updates(changes)); err != nil {
		return err
	}
	return RecordAudit(ctx, s.database, audit.Event{
		TenantID: actor.Tenant, ActorType: "user", ActorID: &actor.User, Action: "sync.job.update",
		ResourceType: "sync_job", ResourceID: strconv.FormatInt(old.ID, 10), Result: "success",
		Before: map[string]any{"enabled": old.Enabled, "cron": old.Cron},
		After:  map[string]any{"enabled": in.Enabled, "cron": cron},
	})
}

func replaceSyncJobOptions(raw json.RawMessage, input map[string]json.RawMessage) (json.RawMessage, error) {
	var previous map[string]json.RawMessage
	if err := json.Unmarshal(raw, &previous); err != nil {
		return nil, err
	}
	result := make(map[string]json.RawMessage, len(input))
	for key, value := range input {
		switch key {
		case "_scheduler", "authorization_generation", "mapping_version_id", "mapping_version":
			return nil, errs.New(errs.ErrInvalidParam, 400, "运行选项包含保留字段")
		case "max_pages_per_run", "max_pages", "page_size", "order_lookback_seconds":
			var n *int
			if json.Unmarshal(value, &n) != nil || n == nil || *n <= 0 {
				return nil, errs.New(errs.ErrInvalidParam, 400, "运行选项必须为正整数")
			}
		}
		result[key] = value
	}
	for _, key := range []string{"_scheduler", "authorization_generation", "mapping_version_id", "mapping_version"} {
		if value, ok := previous[key]; ok {
			result[key] = value
		}
	}
	return json.Marshal(result)
}
