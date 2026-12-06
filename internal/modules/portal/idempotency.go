package portal

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/kernel/httpx"
	"github.com/omwk/go-admin-api/internal/kernel/idem"
)

type mutation func(context.Context, Actor) (any, error)

func (h *handler) write(c *gin.Context, raw []byte, status int, issuesSecret bool, run mutation) {
	actor := portalActor(c)
	input := idem.Input{Key: c.GetHeader("Idempotency-Key"), Method: c.Request.Method, Route: c.FullPath(),
		PathParams: []string{c.Param("id"), c.Param("sid")}, Body: raw}
	if grantID := c.Param("grant_id"); grantID != "" {
		input.PathParams = append(input.PathParams, grantID)
	}
	out, err := h.service.execute(c.Request.Context(), actor, h.requests, input, status, issuesSecret, run)
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	switch status {
	case http.StatusCreated:
		httpx.Created(c, out)
	case http.StatusNoContent:
		httpx.NoContent(c)
	default:
		httpx.OK(c, out)
	}
}

func (s *Service) execute(ctx context.Context, actor Actor, requests idem.Store, input idem.Input, status int, issuesSecret bool, run mutation) (any, error) {
	if input.Key == "" {
		return run(ctx, actor)
	}
	op, err := idem.Prepare(actor.TenantID, actor.UserID, input)
	if err != nil {
		return nil, invalidRequest()
	}
	var out any
	err = s.store.Transaction(ctx, func(tx context.Context) error {
		claim, err := requests.Claim(tx, op)
		if err != nil {
			return portalIdempotencyError(err)
		}
		if claim.Action == idem.Replay {
			out = claim.Result.Body
			return nil
		}
		out, err = run(tx, actor)
		if err != nil {
			return err
		}
		safe := out
		if issuesSecret {
			safe = struct {
				Delivered bool `json:"delivered"`
			}{true}
		}
		result, err := idem.JSONResult(status, safe)
		if err != nil {
			return err
		}
		_, err = requests.Complete(tx, op, result)
		return portalIdempotencyError(err)
	})
	return out, err
}

func portalIdempotencyError(err error) error {
	switch {
	case errors.Is(err, idem.ErrMismatch):
		return errs.New(10006, 409, "幂等键与请求不一致")
	case errors.Is(err, idem.ErrProcessing):
		return errs.New(10004, 409, "请求正在处理")
	default:
		return err
	}
}
