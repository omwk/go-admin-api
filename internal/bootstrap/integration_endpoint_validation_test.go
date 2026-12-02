package bootstrap

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/stretchr/testify/require"
)

func TestIntegrationEndpointValidationIntegration(t *testing.T) {
	f := newIntegrationHTTPFixture(t, false)
	response, envelope := f.request(t, http.MethodPost, "/integrations", integration.Input{
		Name: "Endpoint validation", BaseURL: "https://example.com", AuthType: "none",
	})
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	var definition integration.View
	require.NoError(t, json.Unmarshal(envelope.Data, &definition))
	path := fmt.Sprintf("/integrations/%d/endpoints", definition.ID)

	t.Run("metadata round trip", func(t *testing.T) { assertEndpointParameterMetadata(t, f, path) })
	t.Run("metadata length limits", func(t *testing.T) { assertEndpointParameterLengthLimits(t, f, path) })
	t.Run("templates and legacy requests", func(t *testing.T) { assertEndpointTemplateNormalization(t, f, path) })
	t.Run("validation messages", func(t *testing.T) { assertEndpointValidationMessages(t, f, path) })
}

func assertEndpointParameterMetadata(t *testing.T, f *integrationHTTPFixture, path string) {
	t.Helper()
	doc := readIntegrationOpenAPI(t)
	const listPath = "/api/v1/admin/integrations/{id}/endpoints"
	input := json.RawMessage(`{"code":"metadata","name":"Metadata","method":"GET","path":"/api/x.php","parameters":[{"name":"type","in":"query","type":"string","example":"json","description":"响应格式"}]}`)
	want := `[{"name":"type","in":"query","required":false,"type":"string","example":"json","description":"响应格式"}]`
	response, created := f.request(t, http.MethodPost, path, input)
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	validateOpenAPIResponse(t, doc, listPath, "post", response.Code, response.Body.Bytes())
	var endpoint integration.Endpoint
	require.NoError(t, json.Unmarshal(created.Data, &endpoint))
	require.JSONEq(t, want, endpointParametersJSON(t, created.Data))
	t.Logf("#1 save HTTP %d parameters=%s", response.Code, endpointParametersJSON(t, created.Data))

	detailPath := fmt.Sprintf("%s/%d", path, endpoint.ID)
	response, detail := f.request(t, http.MethodGet, detailPath, nil)
	require.Equal(t, http.StatusOK, response.Code)
	validateOpenAPIResponse(t, doc, listPath+"/{eid}", "get", response.Code, response.Body.Bytes())
	require.JSONEq(t, want, endpointParametersJSON(t, detail.Data))
	t.Logf("#1/#3.1 detail HTTP %d parameters=%s", response.Code, endpointParametersJSON(t, detail.Data))

	response, list := f.request(t, http.MethodGet, path, nil)
	require.Equal(t, http.StatusOK, response.Code)
	validateOpenAPIResponse(t, doc, listPath, "get", response.Code, response.Body.Bytes())
	var endpoints []json.RawMessage
	require.NoError(t, json.Unmarshal(list.Data, &endpoints))
	require.Len(t, endpoints, 1)
	require.JSONEq(t, want, endpointParametersJSON(t, endpoints[0]))
	t.Logf("#12 GET %s HTTP %d parameters=%s", path, response.Code, endpointParametersJSON(t, endpoints[0]))

	update := strings.Replace(string(input), `"example":"json","description":"响应格式"`, `"example":"xml","description":"返回格式"`, 1)
	response, changed := f.request(t, http.MethodPut, detailPath, json.RawMessage(update))
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	validateOpenAPIResponse(t, doc, listPath+"/{eid}", "put", response.Code, response.Body.Bytes())
	updatedParams := strings.Replace(want, `"example":"json","description":"响应格式"`, `"example":"xml","description":"返回格式"`, 1)
	require.JSONEq(t, updatedParams, endpointParametersJSON(t, changed.Data))
}

func endpointParametersJSON(t *testing.T, data json.RawMessage) string {
	t.Helper()
	var endpoint struct{ Parameters json.RawMessage }
	require.NoError(t, json.Unmarshal(data, &endpoint))
	return string(endpoint.Parameters)
}

func assertEndpointParameterLengthLimits(t *testing.T, f *integrationHTTPFixture, path string) {
	t.Helper()
	input := integration.EndpointInput{
		Code: "limits", Name: "Metadata length limits", Method: http.MethodGet, Path: "/api/x.php",
		Parameters: []integration.Parameter{{
			Name: "type", In: "query", Type: "string", Example: strings.Repeat("例", 500), Description: strings.Repeat("说", 200),
		}},
	}
	response, envelope := f.request(t, http.MethodPost, path, input)
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	var endpoint integration.Endpoint
	require.NoError(t, json.Unmarshal(envelope.Data, &endpoint))
	require.Equal(t, input.Parameters, endpoint.Parameters)
	t.Logf("#3 metadata with exactly 500/200 Unicode characters: HTTP %d", response.Code)
}

func assertEndpointTemplateNormalization(t *testing.T, f *integrationHTTPFixture, path string) {
	t.Helper()
	for i, form := range []string{"", `,"body_template":null`, `,"body_template":""`, `,"body_template":{ }`, `,"body_template":[ ]`} {
		payload := json.RawMessage(fmt.Sprintf(`{"code":"legacy-%d","name":"Legacy","method":"GET","path":"/api/x.php","parameters":[{"name":"type","in":"query","type":"string"}]%s}`, i, form))
		response, envelope := f.request(t, http.MethodPost, path, payload)
		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
		require.NotContains(t, string(envelope.Data), "body_template")
		require.NotContains(t, string(envelope.Data), "example")
		require.NotContains(t, string(envelope.Data), "description")
		var endpoint integration.Endpoint
		require.NoError(t, json.Unmarshal(envelope.Data, &endpoint))
		if i == 0 {
			detail, stored := f.request(t, http.MethodGet, fmt.Sprintf("%s/%d", path, endpoint.ID), nil)
			require.Equal(t, http.StatusOK, detail.Code)
			require.JSONEq(t, `[{"name":"type","in":"query","required":false,"type":"string"}]`, endpointParametersJSON(t, stored.Data))
		}
		t.Logf("#2/#3.1/#4 template=%q HTTP %d; example, description and body_template omitted", form, response.Code)
	}

	payload := json.RawMessage(`{"code":"legacy-post","name":"Legacy POST","method":"POST","path":"/api/{id}","parameters":[{"name":"id","in":"path","type":"integer"},{"name":"q","in":"body","type":"string"}],"body_template":{"q":"{{q}}"},"pagination_mode":"cursor","cursor_path":"next"}`)
	response, envelope := f.request(t, http.MethodPost, path, payload)
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	var endpoint integration.Endpoint
	require.NoError(t, json.Unmarshal(envelope.Data, &endpoint))
	require.JSONEq(t, `{"q":"{{q}}"}`, string(endpoint.BodyTemplate))
	t.Logf("#10 valid POST with path/body placeholders and cursor_path: HTTP %d", response.Code)

	updated, result := f.request(t, http.MethodPut, fmt.Sprintf("%s/%d", path, endpoint.ID), json.RawMessage(
		`{"code":"legacy-post","name":"Legacy POST","method":"GET","path":"/api/x.php","body_template":{}}`))
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	require.NotContains(t, string(result.Data), "body_template")
}

func assertEndpointValidationMessages(t *testing.T, f *integrationHTTPFixture, path string) {
	t.Helper()
	doc := readIntegrationOpenAPI(t)
	for _, tc := range []struct {
		name, method, fields, message string
	}{
		{"example length", "GET", `"parameters":[{"name":"type","in":"query","type":"string","example":"` + strings.Repeat("例", 501) + `"}]`, "参数 type 的 example 不能超过 500 字符"},
		{"description length", "GET", `"parameters":[{"name":"type","in":"query","type":"string","description":"` + strings.Repeat("说", 201) + `"}]`, "参数 type 的 description 不能超过 200 字符"},
		{"GET body", "GET", `"body_template":{"value":"fixture-body-marker"}`, "GET 请求不支持 body 模板"},
		{"path placeholder", "GET", `"parameters":[{"name":"type","in":"path","type":"string"}]`, "参数 type 声明为 path，但路径 /api/x.php 中缺少 {type}"},
		{"body placeholder", "POST", `"parameters":[{"name":"q","in":"body","type":"string"}],"body_template":{"value":"fixture-body-marker"}`, "参数 q 声明为 body，但 body 模板中缺少 {{q}}"},
		{"duplicate name", "GET", `"parameters":[{"name":"type","in":"query","type":"string"},{"name":"type","in":"query","type":"string"}]`, "参数名 type 重复"},
		{"invalid location", "GET", `"parameters":[{"name":"type","in":"header","type":"string"}]`, "参数 type 的位置必须是 path、query 或 body"},
		{"invalid type", "GET", `"parameters":[{"name":"type","in":"query","type":"object"}]`, "参数 type 的类型必须是 string、number、integer 或 boolean"},
		{"cursor path", "GET", `"pagination_mode":"cursor"`, "分页方式为 cursor 时必须填写 cursor_path"},
		{"unknown parameter field", "GET", `"parameters":[{"name":"type","in":"query","type":"string","unexpected_field":"fixture-body-marker"}]`, "请求体包含未知字段：unexpected_field"},
		{"invalid path", "GET", `"path":"/api/x.php?fixture-body-marker"`, "路径必须以 / 开头且不能包含 ? # \\"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := map[string]any{"code": "invalid", "name": "Invalid", "method": tc.method, "path": "/api/x.php"}
			require.NoError(t, json.Unmarshal([]byte("{"+tc.fields+"}"), &payload))
			response, envelope := f.request(t, http.MethodPost, path, payload)
			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
			validateOpenAPIResponse(t, doc, "/api/v1/admin/integrations/{id}/endpoints", "post", response.Code, response.Body.Bytes())
			require.Equal(t, 10001, envelope.Code)
			var body struct{ Message string }
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			require.Equal(t, tc.message, body.Message)
			require.NotContains(t, response.Body.String(), "fixture-body-marker")
			t.Logf("HTTP %d code=%d message=%q", response.Code, envelope.Code, body.Message)
		})
	}
}
