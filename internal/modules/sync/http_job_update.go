package sync

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/kernel/httpx"
	"github.com/omwk/go-admin-api/internal/kernel/idem"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/sync/repo"
	"github.com/robfig/cron/v3"
)

func (s *Management) updateJob(c *gin.Context) {
	id, err := syncID(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	input, keyed, err := httpx.ExtractIdempotency(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	update, err := decodeJobUpdate(c)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	var operation *idem.Operation
	if keyed {
		a := identity.AdminActor(c)
		op, err := idem.Prepare(a.User.TenantID, a.User.ID, input)
		if err != nil {
			httpx.Fail(c, invalid())
			return
		}
		operation = &op
	}
	job, err := s.store.UpdateJob(c.Request.Context(), id, update, operation)
	switch {
	case errors.Is(err, idem.ErrMismatch):
		err = errs.New(errs.ErrIdempotencyMismatch, 409, "幂等请求不一致")
	case errors.Is(err, idem.ErrProcessing):
		err = errs.New(errs.ErrConflict, 409, "请求处理中")
	}
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, job)
}

func decodeJobUpdate(c *gin.Context) (repo.JobUpdate, error) {
	var input struct {
		Enabled *bool           `json:"enabled"`
		Cron    json.RawMessage `json:"cron"`
		Options json.RawMessage `json:"options"`
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return repo.JobUpdate{}, invalid()
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var extra any
	if decoder.Decode(&input) != nil || input.Enabled == nil || decoder.Decode(&extra) != io.EOF {
		return repo.JobUpdate{}, invalid()
	}
	update := repo.JobUpdate{Enabled: *input.Enabled}
	if input.Cron != nil {
		var spec string
		if json.Unmarshal(input.Cron, &spec) != nil || len(strings.Fields(spec)) != 5 {
			return repo.JobUpdate{}, invalid()
		}
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
		if _, err := parser.Parse(spec); err != nil {
			return repo.JobUpdate{}, invalid()
		}
		update.Cron = &spec
	}
	if input.Options != nil && (json.Unmarshal(input.Options, &update.Options) != nil || update.Options == nil) {
		return repo.JobUpdate{}, invalid()
	}
	return update, nil
}
