package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/kernel/audit"
	"github.com/omwk/go-admin-api/internal/kernel/httpx"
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
	if decoder.Decode(target) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		httpx.Fail(c, invalid())
		return false
	}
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
