package bootstrap

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/omwk/go-admin-api/internal/modules/identity"
	"github.com/omwk/go-admin-api/internal/modules/portal"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func readPortalContract(t *testing.T) contractMap {
	t.Helper()
	raw, err := os.ReadFile("../../api/openapi/portal.yaml")
	require.NoError(t, err)
	var doc contractMap
	require.NoError(t, yaml.Unmarshal(raw, &doc))
	return doc
}

func TestGatewayPortalOpenAPIContract(t *testing.T) {
	doc := readPortalContract(t)
	paths := doc["paths"].(contractMap)
	require.NotEmpty(t, doc["security"])
	router := gin.New()
	require.NoError(t, portal.RegisterRoutes(router, &identity.AuthService{}, &portal.Service{}, newIdempotencyStore(nil), ""))
	params := strings.NewReplacer(":id", "{id}", ":sid", "{sid}", ":grant_id", "{grant_id}")
	actual := make(map[string]bool)
	for _, route := range router.Routes() {
		path, method := params.Replace(route.Path), strings.ToLower(route.Method)
		operation := paths[path].(contractMap)[method].(contractMap)
		require.NotContains(t, operation, "x-permission")
		actual[method+" "+path] = true
		concrete := strings.NewReplacer("{id}", "1", "{sid}", "1", "{grant_id}", "1").Replace(path)
		out := httptest.NewRecorder()
		router.ServeHTTP(out, httptest.NewRequest(route.Method, concrete, nil))
		require.Equal(t, http.StatusUnauthorized, out.Code)
		validateOpenAPIResponse(t, doc, path, method, out.Code, out.Body.Bytes())
	}
	for path, item := range paths {
		for method := range item.(contractMap) {
			require.Contains(t, actual, method+" "+path)
		}
	}
}
