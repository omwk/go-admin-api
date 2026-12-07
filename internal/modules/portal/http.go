package portal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/kernel/httpx"
	"github.com/omwk/go-admin-api/internal/kernel/idem"
	"github.com/omwk/go-admin-api/internal/modules/identity"
)

const maxBodyBytes = 64 << 10

type handler struct {
	service       *Service
	requests      idem.Store
	publicBaseURL string
	tryLimiter    TryLimiter
}

// RegisterRoutes exposes portal operations to authenticated users without RBAC permissions.
func RegisterRoutes(router *gin.Engine, auth *identity.AuthService, service *Service, requests idem.Store, publicBaseURL string, limiters ...TryLimiter) error {
	if router == nil || auth == nil || service == nil || requests == nil {
		return errors.New("portal route dependencies are required")
	}
	h := &handler{service: service, requests: requests, publicBaseURL: publicBaseURL}
	if len(limiters) > 0 {
		h.tryLimiter = limiters[0]
	}
	group := router.Group("/api/v1/portal", identity.JWTAuth(auth))
	group.GET("/meta", h.meta)
	group.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if c.FullPath() == "/api/v1/portal/account" {
			c.Next()
			return
		}
		if err := h.service.EnsureAccount(c.Request.Context(), portalActor(c)); err != nil {
			httpx.Fail(c, err)
			return
		}
		c.Next()
	})
	group.GET("/account", h.account)
	group.GET("/wallet/txns", h.walletTxns)
	group.POST("/redeem", h.redeem)
	group.GET("/keys", h.keys)
	group.GET("/keys/:id", h.key)
	group.POST("/keys", h.createKey)
	group.PATCH("/keys/:id", h.updateKey)
	group.POST("/keys/:id/secrets", h.rotateKey)
	group.POST("/keys/:id/secrets/:sid/revoke", h.revokeKey)
	group.GET("/routes", h.routes)
	group.GET("/routes/:id", h.route)
	group.GET("/keys/:id/routes", h.keyRoutes)
	group.POST("/keys/:id/routes", h.subscribeRoute)
	group.POST("/keys/:id/try", h.tryRoute)
	group.DELETE("/keys/:id/routes/:grant_id", h.unsubscribeRoute)
	group.GET("/usage", h.usage)
	group.GET("/usage/summary", h.usageSummary)
	return nil
}

func (h *handler) meta(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	httpx.OK(c, struct {
		PublicBaseURL    string `json:"public_base_url"`
		SignatureVersion string `json:"signature_version"`
	}{PublicBaseURL: h.publicBaseURL, SignatureVersion: "2"})
}

func (h *handler) account(c *gin.Context) {
	out, err := h.service.Account(c.Request.Context(), portalActor(c))
	respond(c, out, err)
}

func (h *handler) walletTxns(c *gin.Context) {
	page, err := queryInt(c, "page")
	if err == nil {
		var size int
		size, err = queryInt(c, "page_size")
		if err == nil {
			var out TxnPage
			out, err = h.service.WalletTxns(c.Request.Context(), portalActor(c), page, size)
			respond(c, out, err)
			return
		}
	}
	respond(c, nil, err)
}

func (h *handler) redeem(c *gin.Context) {
	var in struct {
		Code string `json:"code"`
	}
	raw, err := decodeBody(c, &in)
	if err != nil {
		respond(c, nil, err)
		return
	}
	h.write(c, raw, http.StatusOK, false, func(ctx context.Context, actor Actor) (any, error) {
		out, err := h.service.Redeem(ctx, actor, in.Code)
		return struct {
			BalanceCents int64 `json:"balance_cents"`
		}{out.BalanceCents}, err
	})
}

func (h *handler) keys(c *gin.Context) {
	out, err := h.service.Keys(c.Request.Context(), portalActor(c))
	respond(c, out, err)
}

func (h *handler) key(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		respond(c, nil, err)
		return
	}
	out, err := h.service.Key(c.Request.Context(), portalActor(c), id)
	respond(c, out, err)
}

func (h *handler) createKey(c *gin.Context) {
	var in struct {
		Name        string   `json:"name"`
		IPWhitelist []string `json:"ip_whitelist"`
	}
	raw, err := decodeBody(c, &in)
	if err != nil {
		respond(c, nil, err)
		return
	}
	h.write(c, raw, http.StatusCreated, true, func(ctx context.Context, actor Actor) (any, error) {
		return h.service.CreateKey(ctx, actor, in.Name, in.IPWhitelist)
	})
}

func (h *handler) updateKey(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	var in struct {
		Status                 *string `json:"status"`
		SpendLimitDailyCents   *int64  `json:"spend_limit_daily_cents"`
		SpendLimitMonthlyCents *int64  `json:"spend_limit_monthly_cents"`
	}
	raw, err := decodeBody(c, &in)
	if err != nil {
		respond(c, nil, err)
		return
	}
	h.write(c, raw, http.StatusOK, false, func(ctx context.Context, actor Actor) (any, error) {
		return h.service.UpdateKey(ctx, actor, id, in.Status, in.SpendLimitDailyCents, in.SpendLimitMonthlyCents)
	})
}

func (h *handler) rotateKey(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		respond(c, nil, err)
		return
	}
	h.write(c, nil, http.StatusCreated, true, func(ctx context.Context, actor Actor) (any, error) {
		return h.service.RotateKey(ctx, actor, id)
	})
}

func (h *handler) revokeKey(c *gin.Context) {
	id, err := pathID(c, "id")
	var secretID int64
	if err == nil {
		secretID, err = pathID(c, "sid")
	}
	if err != nil {
		respond(c, nil, err)
		return
	}
	h.write(c, nil, http.StatusNoContent, false, func(ctx context.Context, actor Actor) (any, error) {
		return nil, h.service.RevokeKeySecret(ctx, actor, id, secretID)
	})
}

func (h *handler) usage(c *gin.Context) {
	out, err := h.service.Usage(c.Request.Context(), portalActor(c), c.Request.URL.Query())
	respond(c, out, err)
}

func (h *handler) usageSummary(c *gin.Context) {
	out, err := h.service.UsageSummary(c.Request.Context(), portalActor(c), c.Request.URL.Query())
	respond(c, out, err)
}

func decodeBody(c *gin.Context, target any) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxBodyBytes+1))
	if err != nil || len(raw) > maxBodyBytes {
		return nil, invalidRequest()
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return nil, invalidRequest()
	}
	return raw, nil
}

func pathID(c *gin.Context, name string) (int64, error) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		return 0, invalidRequest()
	}
	return id, nil
}

func queryInt(c *gin.Context, name string) (int, error) {
	raw := c.Query(name)
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, invalidRequest()
	}
	return value, nil
}

func portalActor(c *gin.Context) Actor {
	claims := identity.AuthClaims(c)
	userID, _ := strconv.ParseInt(claims.Subject, 10, 64)
	return Actor{TenantID: claims.TenantID, UserID: userID}
}

func respond(c *gin.Context, out any, err error) {
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	httpx.OK(c, out)
}
