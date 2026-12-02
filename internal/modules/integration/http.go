package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/kernel/audit"
	"github.com/omwk/go-admin-api/internal/kernel/httpx"
	"github.com/omwk/go-admin-api/internal/kernel/logger"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
)

const maxRequestBytes = 1 << 20

type adminRoute struct {
	method     string
	path       string
	permission string
}

func adminRoutes() []adminRoute {
	return []adminRoute{
		{http.MethodGet, "/integrations", permission.IntegrationList},
		{http.MethodPost, "/integrations", permission.IntegrationManage},
		{http.MethodGet, "/integrations/:id", permission.IntegrationList},
		{http.MethodPut, "/integrations/:id", permission.IntegrationManage},
		{http.MethodPut, "/integrations/:id/credentials", permission.IntegrationManage},
		{http.MethodPost, "/integrations/:id/credentials/reveal", permission.IntegrationManage},
		{http.MethodPost, "/integrations/:id/test", permission.IntegrationDebug},
		{http.MethodDelete, "/integrations/:id", permission.IntegrationManage},
		{http.MethodGet, "/integrations/:id/endpoints", permission.IntegrationList},
		{http.MethodPost, "/integrations/:id/endpoints", permission.IntegrationManage},
		{http.MethodGet, "/integrations/:id/endpoints/:eid", permission.IntegrationList},
		{http.MethodPut, "/integrations/:id/endpoints/:eid", permission.IntegrationManage},
		{http.MethodDelete, "/integrations/:id/endpoints/:eid", permission.IntegrationManage},
		{http.MethodPost, "/integrations/:id/endpoints/:eid/debug", permission.IntegrationDebug},
		{http.MethodGet, "/integration-calls", permission.IntegrationCallRead},
	}
}

// RegisterAdminRoutes registers tenant-authenticated CRUD and credential operations.
func RegisterAdminRoutes(router *gin.Engine, auth *identity.AuthService, profiles *identity.ProfileService, service *Service) error {
	if router == nil || auth == nil || profiles == nil || service == nil {
		return invalid()
	}
	group := router.Group("/api/v1/admin", identity.JWTAuth(auth))
	for _, route := range adminRoutes() {
		guard, err := identity.RequirePerm(profiles, route.permission)
		if err != nil {
			return err
		}
		group.Handle(route.method, route.path, guard, func(c *gin.Context) { handleAdmin(c, service, route) })
	}
	return nil
}

func handleAdmin(c *gin.Context, service *Service, route adminRoute) {
	actorInfo := identity.AdminActor(c)
	actor := Actor{TenantID: actorInfo.User.TenantID, UserID: actorInfo.User.ID}
	ctx := audit.WithRequestMeta(c.Request.Context(), audit.RequestMeta{
		IP: c.ClientIP(), UserAgent: c.Request.UserAgent(), RequestID: c.GetHeader("X-Request-ID"),
	})
	id := int64(0)
	if c.Param("id") != "" {
		parsed, err := strconv.ParseInt(c.Param("id"), 10, 64)
		if err != nil || parsed <= 0 {
			httpx.Fail(c, invalid())
			return
		}
		id = parsed
	}
	eid := int64(0)
	if c.Param("eid") != "" {
		parsed, err := strconv.ParseInt(c.Param("eid"), 10, 64)
		if err != nil || parsed <= 0 {
			httpx.Fail(c, invalid())
			return
		}
		eid = parsed
	}
	if strings.Contains(route.path, "/endpoints") || route.path == "/integration-calls" {
		handleEndpointAdmin(ctx, c, service, actor, id, eid, route)
		return
	}
	switch route.method + " " + route.path {
	case "GET /integrations":
		handleList(c, service, actor)
	case "POST /integrations":
		var input Input
		if !decodeBody(c, &input) {
			return
		}
		out, err := service.Create(ctx, actor, input)
		respond(c, out, http.StatusCreated, err)
	case "GET /integrations/:id":
		out, err := service.Get(ctx, actor, id)
		respond(c, out, http.StatusOK, err)
	case "PUT /integrations/:id":
		var input UpdateInput
		if !decodeBody(c, &input) {
			return
		}
		out, err := service.Update(ctx, actor, id, input)
		respond(c, out, http.StatusOK, err)
	case "PUT /integrations/:id/credentials":
		var input CredentialInput
		if !decodeBody(c, &input) {
			return
		}
		out, err := service.UpdateCredentials(ctx, actor, id, input.Credentials)
		respond(c, out, http.StatusOK, err)
	case "POST /integrations/:id/credentials/reveal":
		c.Header("Cache-Control", "no-store")
		out, err := service.Reveal(ctx, actor, id)
		respond(c, out, http.StatusOK, err)
	case "POST /integrations/:id/test":
		c.Header("Cache-Control", "no-store")
		out, err := service.Test(ctx, actor, id)
		respond(c, out, http.StatusOK, err)
	case "DELETE /integrations/:id":
		if err := service.Delete(ctx, actor, id); err != nil {
			httpx.Fail(c, err)
			return
		}
		httpx.NoContent(c)
	}
}

func handleEndpointAdmin(ctx context.Context, c *gin.Context, service *Service, actor Actor, id, eid int64, route adminRoute) {
	switch route.method + " " + route.path {
	case "GET /integrations/:id/endpoints":
		out, err := service.ListEndpoints(ctx, actor, id)
		respond(c, out, http.StatusOK, err)
	case "POST /integrations/:id/endpoints":
		var in EndpointInput
		if !decodeEndpointBody(c, &in) {
			return
		}
		out, err := service.SaveEndpoint(ctx, actor, id, 0, in)
		respond(c, out, http.StatusCreated, err)
	case "GET /integrations/:id/endpoints/:eid":
		out, err := service.GetEndpoint(ctx, actor, id, eid)
		respond(c, out, http.StatusOK, err)
	case "PUT /integrations/:id/endpoints/:eid":
		var in EndpointInput
		if !decodeEndpointBody(c, &in) {
			return
		}
		out, err := service.SaveEndpoint(ctx, actor, id, eid, in)
		respond(c, out, http.StatusOK, err)
	case "DELETE /integrations/:id/endpoints/:eid":
		if err := service.DeleteEndpoint(ctx, actor, id, eid); err != nil {
			httpx.Fail(c, err)
			return
		}
		httpx.NoContent(c)
	case "POST /integrations/:id/endpoints/:eid/debug":
		var in DebugInput
		if !decodeBody(c, &in) {
			return
		}
		c.Header("Cache-Control", "no-store")
		out, err := service.Debug(ctx, actor, id, eid, in, logger.TraceID(ctx))
		respond(c, out, http.StatusOK, err)
	case "GET /integration-calls":
		handleCalls(c, service, actor)
	}
}

func handleCalls(c *gin.Context, service *Service, actor Actor) {
	var f CallFilter
	var err error
	for key, target := range map[string]*int64{"integration_id": &f.IntegrationID, "endpoint_id": &f.EndpointID} {
		if raw := c.Query(key); raw != "" {
			*target, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || *target <= 0 {
				httpx.Fail(c, invalid())
				return
			}
		}
	}
	f.Status = c.Query("status")
	f.Page = 1
	f.PageSize = 20
	if c.Query("page") != "" {
		f.Page, err = strconv.Atoi(c.Query("page"))
	}
	if err == nil && c.Query("page_size") != "" {
		f.PageSize, err = strconv.Atoi(c.Query("page_size"))
	}
	if err != nil {
		httpx.Fail(c, invalid())
		return
	}
	for key, target := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
		if raw := c.Query(key); raw != "" {
			*target, err = time.Parse(time.RFC3339, raw)
			if err != nil {
				httpx.Fail(c, invalid())
				return
			}
		}
	}
	out, err := service.ListCalls(c.Request.Context(), actor, f)
	respond(c, out, http.StatusOK, err)
}

func handleList(c *gin.Context, service *Service, actor Actor) {
	page, pageSize := 1, 20
	var err error
	if raw := c.Query("page"); raw != "" {
		page, err = strconv.Atoi(raw)
	}
	if err == nil {
		if raw := c.Query("page_size"); raw != "" {
			pageSize, err = strconv.Atoi(raw)
		}
	}
	if err != nil {
		httpx.Fail(c, invalid())
		return
	}
	out, err := service.List(c.Request.Context(), actor, page, pageSize)
	respond(c, out, http.StatusOK, err)
}

func decodeBody(c *gin.Context, target any) bool {
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRequestBytes+1))
	if err != nil || len(raw) > maxRequestBytes {
		httpx.Fail(c, invalid())
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err = decoder.Decode(target)
	if decoder.Decode(&struct{}{}) != io.EOF {
		httpx.Fail(c, invalid())
		return false
	}
	if err != nil {
		httpx.Fail(c, requestDecodeError(err))
		return false
	}
	return true
}

func decodeEndpointBody(c *gin.Context, in *EndpointInput) bool {
	// Keep the original property order and distinguish JSON null from a string.
	var wire struct {
		*EndpointInput
		ResponseNotes json.RawMessage `json:"response_notes"`
	}
	wire.EndpointInput = in
	if !decodeBody(c, &wire) {
		return false
	}
	notes, err := decodeResponseNotes(wire.ResponseNotes)
	if err != nil {
		httpx.Fail(c, err)
		return false
	}
	in.ResponseNotes = notes
	return true
}

func respond(c *gin.Context, value any, status int, err error) {
	if err != nil {
		httpx.Fail(c, err)
		return
	}
	if status == http.StatusCreated {
		httpx.Created(c, value)
		return
	}
	httpx.OK(c, value)
}
