package portal

import (
	"context"
	"net"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
)

func (h *handler) routes(c *gin.Context) {
	out, err := h.service.Routes(c.Request.Context(), portalActor(c))
	respond(c, out, err)
}

func (h *handler) route(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		respond(c, nil, err)
		return
	}
	out, err := h.service.Route(c.Request.Context(), portalActor(c), id)
	respond(c, out, err)
}

func (h *handler) tryRoute(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		respond(c, nil, err)
		return
	}
	var in gateway.TryInput
	if _, err := decodeBody(c, &in); err != nil {
		respond(c, nil, err)
		return
	}
	source := net.JoinHostPort(c.ClientIP(), "0")
	out, err := h.service.Try(c.Request.Context(), portalActor(c), id, in, source, h.tryLimiter)
	respond(c, out, err)
}

func (h *handler) keyRoutes(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		respond(c, nil, err)
		return
	}
	out, err := h.service.KeyRoutes(c.Request.Context(), portalActor(c), id)
	respond(c, out, err)
}

func (h *handler) subscribeRoute(c *gin.Context) {
	id, err := pathID(c, "id")
	if err != nil {
		respond(c, nil, err)
		return
	}
	var in struct {
		RouteID int64 `json:"route_id"`
	}
	raw, err := decodeBody(c, &in)
	if err != nil {
		respond(c, nil, err)
		return
	}
	h.write(c, raw, http.StatusCreated, false, func(ctx context.Context, actor Actor) (any, error) {
		return h.service.SubscribeRoute(ctx, actor, id, in.RouteID)
	})
}

func (h *handler) unsubscribeRoute(c *gin.Context) {
	id, err := pathID(c, "id")
	var grantID int64
	if err == nil {
		grantID, err = pathID(c, "grant_id")
	}
	if err != nil {
		respond(c, nil, err)
		return
	}
	h.write(c, nil, http.StatusNoContent, false, func(ctx context.Context, actor Actor) (any, error) {
		return nil, h.service.UnsubscribeRoute(ctx, actor, id, grantID)
	})
}
