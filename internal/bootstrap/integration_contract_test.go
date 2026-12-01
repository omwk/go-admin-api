package bootstrap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/identity/permission"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func readIntegrationOpenAPI(t *testing.T) contractMap {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "api", "openapi", "integration.yaml"))
	require.NoError(t, err)
	var document contractMap
	require.NoError(t, yaml.Unmarshal(raw, &document))
	return document
}

func TestIntegrationOpenAPIContract(t *testing.T) {
	document := readIntegrationOpenAPI(t)
	paths := document["paths"].(contractMap)
	documented := map[string]string{}
	for path, rawPath := range paths {
		for method, rawOperation := range rawPath.(contractMap) {
			if method == "parameters" {
				continue
			}
			operation := rawOperation.(contractMap)
			code := operation["x-permission"].(string)
			require.NoError(t, permission.Registered(code))
			documented[strings.ToUpper(method)+" "+path] = code
		}
	}
	want := map[string]string{
		"GET /api/v1/admin/integrations":                             permission.IntegrationList,
		"POST /api/v1/admin/integrations":                            permission.IntegrationManage,
		"GET /api/v1/admin/integrations/{id}":                        permission.IntegrationList,
		"PUT /api/v1/admin/integrations/{id}":                        permission.IntegrationManage,
		"DELETE /api/v1/admin/integrations/{id}":                     permission.IntegrationManage,
		"PUT /api/v1/admin/integrations/{id}/credentials":            permission.IntegrationManage,
		"POST /api/v1/admin/integrations/{id}/credentials/reveal":    permission.IntegrationManage,
		"POST /api/v1/admin/integrations/{id}/test":                  permission.IntegrationDebug,
		"GET /api/v1/admin/integrations/{id}/endpoints":              permission.IntegrationList,
		"POST /api/v1/admin/integrations/{id}/endpoints":             permission.IntegrationManage,
		"GET /api/v1/admin/integrations/{id}/endpoints/{eid}":        permission.IntegrationList,
		"PUT /api/v1/admin/integrations/{id}/endpoints/{eid}":        permission.IntegrationManage,
		"DELETE /api/v1/admin/integrations/{id}/endpoints/{eid}":     permission.IntegrationManage,
		"POST /api/v1/admin/integrations/{id}/endpoints/{eid}/debug": permission.IntegrationDebug,
		"GET /api/v1/admin/integration-calls":                        permission.IntegrationCallRead,
	}
	require.Equal(t, want, documented)
	service, err := integration.NewService(&integrationStore{}, nil, false, time.Now)
	require.NoError(t, err)
	router := gin.New()
	require.NoError(t, integration.RegisterAdminRoutes(router, &identity.AuthService{}, &identity.ProfileService{}, service))
	registered := map[string]string{}
	for _, route := range router.Routes() {
		path := strings.ReplaceAll(strings.ReplaceAll(route.Path, ":id", "{id}"), ":eid", "{eid}")
		registered[route.Method+" "+path] = ""
	}
	require.Equal(t, keysOf(want), keysOf(registered))
	t.Logf("#14 OpenAPI operations=%d; documented method/path set matches Gin routes", len(registered))
}

func keysOf(values map[string]string) map[string]bool {
	keys := make(map[string]bool, len(values))
	for key := range values {
		keys[key] = true
	}
	return keys
}

func TestIntegrationEndpointParameterOpenAPI(t *testing.T) {
	doc := readIntegrationOpenAPI(t)
	schemas := doc["components"].(contractMap)["schemas"].(contractMap)
	parameter := schemas["Parameter"].(contractMap)
	properties := parameter["properties"].(contractMap)
	require.Equal(t, false, parameter["additionalProperties"])
	require.ElementsMatch(t, []any{"name", "in", "type"}, parameter["required"])
	for field, length := range map[string]int{"example": 500, "description": 200} {
		require.Equal(t, "string", properties[field].(contractMap)["type"])
		require.Equal(t, length, properties[field].(contractMap)["maxLength"])
	}
	raw, err := json.Marshal(integration.Parameter{Name: "type", In: "query", Required: true, Type: "string", Example: "json", Description: "Response format"})
	require.NoError(t, err)
	var value contractMap
	require.NoError(t, json.Unmarshal(raw, &value))
	validateContract(t, doc, parameter, value)
	require.Len(t, properties, len(value))
	t.Log("Parameter fields match Go JSON in both directions, with maxLength 500/200")
}
