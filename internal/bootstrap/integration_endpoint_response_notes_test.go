package bootstrap

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/omwk/go-admin-api/internal/kernel/httpx"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"github.com/stretchr/testify/require"
)

func TestIntegrationEndpointResponseNotesIntegration(t *testing.T) {
	f := newIntegrationHTTPFixture(t, false)
	created, envelope := f.request(t, http.MethodPost, "/integrations", integration.Input{
		Name: "Response notes", BaseURL: "https://example.com", AuthType: "none",
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var definition integration.View
	require.NoError(t, json.Unmarshal(envelope.Data, &definition))
	path := fmt.Sprintf("/integrations/%d", definition.ID)
	t.Logf("#5 existing integration create: HTTP %d", created.Code)
	t.Run("unknown fields", func(t *testing.T) { assertUnknownIntegrationFields(t, f, path) })
	t.Run("save read and update", func(t *testing.T) { assertResponseNotesRoundTrip(t, f, path+"/endpoints") })
	t.Run("validation", func(t *testing.T) { assertResponseNotesValidation(t, f, path+"/endpoints") })
	t.Run("sample warning", func(t *testing.T) { assertResponseNotesSampleWarning(t, f, path+"/endpoints") })
}

func assertUnknownIntegrationFields(t *testing.T, f *integrationHTTPFixture, path string) {
	t.Helper()
	for _, tc := range []struct{ label, body, message string }{
		{"#1 headers", `{"headers":{}}`, "请求体包含未知字段：headers"},
		{"#2 first response", `{"z_first":{},"a_second":{}}`, "请求体包含未知字段：z_first"},
		{"#2 second response", `{"z_first":{},"a_second":{}}`, "请求体包含未知字段：z_first"},
		{"#3 wrong type", `{"credentials":42}`, "请求参数无效"},
		{"#4 invalid JSON", `{"credentials":`, "请求参数无效"},
		{"#4 trailing JSON", `{"headers":{}} {}`, "请求参数无效"},
		{"#6 value redacted", `{"unknown":"fixture-value-marker"}`, "请求体包含未知字段：unknown"},
		{"#6 Unicode limit", `{"` + strings.Repeat("界", 64) + `后缀":{}}`, "请求体包含未知字段：" + strings.Repeat("界", 64)},
		{"#6 escaped name", `{"a\"b":{"nested":"fixture-value-marker"}}`, `请求体包含未知字段：a"b`},
	} {
		response, result := integrationRequestRaw(t, f.router, f.bearer, http.MethodPut, path+"/credentials", []byte(tc.body))
		require.Equal(t, http.StatusBadRequest, response.Code, tc.label)
		require.Equal(t, 10001, result.Code, tc.label)
		var body struct{ Message string }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		require.Equal(t, tc.message, body.Message, tc.label)
		require.NotContains(t, response.Body.String(), "fixture-value-marker")
		t.Logf("%s: HTTP %d %s", tc.label, response.Code, response.Body.String())
	}
}

func assertResponseNotesRoundTrip(t *testing.T, f *integrationHTTPFixture, path string) {
	t.Helper()
	doc := readIntegrationOpenAPI(t)
	assertResponseNotesOpenAPI(t, doc)
	const listPath = "/api/v1/admin/integrations/{id}/endpoints"
	const detailPath = listPath + "/{eid}"
	const input = `{"code":"notes","name":"Notes","method":"GET","path":"/items","response_notes":{"z":"last","aa":"first"}}`
	const sortedNotes = `{"aa":"first","z":"last"}`
	var requestValue any
	require.NoError(t, json.Unmarshal([]byte(input), &requestValue))
	for _, operation := range [][2]string{{listPath, "post"}, {detailPath, "put"}} {
		schema := doc["paths"].(contractMap)[operation[0]].(contractMap)[operation[1]].(contractMap)["requestBody"].(contractMap)["content"].(contractMap)["application/json"].(contractMap)["schema"].(contractMap)
		validateContract(t, doc, schema, requestValue)
	}
	created, result := f.request(t, http.MethodPost, path, json.RawMessage(input))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	validateOpenAPIResponse(t, doc, listPath, "post", created.Code, created.Body.Bytes())
	require.Equal(t, sortedNotes, responseNotesJSON(t, result.Data))
	var endpoint integration.Endpoint
	require.NoError(t, json.Unmarshal(result.Data, &endpoint))
	detailURL := fmt.Sprintf("%s/%d", path, endpoint.ID)
	detail, read := f.request(t, http.MethodGet, detailURL, nil)
	require.Equal(t, http.StatusOK, detail.Code, detail.Body.String())
	validateOpenAPIResponse(t, doc, detailPath, "get", detail.Code, detail.Body.Bytes())
	require.Equal(t, sortedNotes, responseNotesJSON(t, read.Data))
	t.Logf("#8 create HTTP %d, GET HTTP %d, response_notes=%s", created.Code, detail.Code, responseNotesJSON(t, read.Data))

	update := strings.Replace(input, `"z":"last","aa":"first"`, `"title":"updated"`, 1)
	updated, _ := f.request(t, http.MethodPut, detailURL, json.RawMessage(update))
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	validateOpenAPIResponse(t, doc, detailPath, "put", updated.Code, updated.Body.Bytes())
	_, read = f.request(t, http.MethodGet, detailURL, nil)
	require.Equal(t, `{"title":"updated"}`, responseNotesJSON(t, read.Data))
	t.Logf("#8 update HTTP %d, GET response_notes=%s", updated.Code, responseNotesJSON(t, read.Data))
	assertEmptyResponseNotes(t, f, path, detailURL)
	t.Log("#14 OpenAPI request schemas and POST/PUT/GET response schemas matched actual JSON")
}

func assertEmptyResponseNotes(t *testing.T, f *integrationHTTPFixture, list, detail string) {
	t.Helper()
	created, result := f.request(t, http.MethodPost, list, json.RawMessage(`{"code":"legacy","name":"Legacy","method":"GET","path":"/items"}`))
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	require.Equal(t, "{}", responseNotesJSON(t, result.Data))
	cleared, result := f.request(t, http.MethodPut, detail, json.RawMessage(`{"code":"notes","name":"Notes","method":"GET","path":"/items","response_notes":{}}`))
	require.Equal(t, http.StatusOK, cleared.Code, cleared.Body.String())
	require.Equal(t, "{}", responseNotesJSON(t, result.Data))
	_, read := f.request(t, http.MethodGet, detail, nil)
	require.Equal(t, "{}", responseNotesJSON(t, read.Data))
	t.Logf("#9 omitted POST HTTP %d; explicit empty PUT HTTP %d and GET: response_notes={}", created.Code, cleared.Code)
}

func assertResponseNotesValidation(t *testing.T, f *integrationHTTPFixture, path string) {
	t.Helper()
	entries := make([]string, 101)
	for i := range entries {
		entries[i] = fmt.Sprintf(`"%03d":""`, i)
	}
	const base = `{"code":"limits","name":"Limits","method":"GET","path":"/items","response_notes":%s}`
	long := strings.Repeat("界", 301)
	for _, tc := range []struct{ label, notes, message string }{
		{"#10 path", `{"z":"ok","ok":"ok","` + long + `":""}`, "响应说明的第 3 项路径不能超过 300 字符"},
		{"#10 description", `{"z":"ok","a":"` + long + `"}`, "响应说明的第 2 项说明不能超过 300 字符"},
		{"#11 count", "{" + strings.Join(entries, ",") + "}", "响应说明最多 100 项，第 101 项超出限制"},
		{"#12 number", `{"z":"ok","a":7315}`, "响应说明的第 2 项说明必须是字符串"},
		{"#12 null value", `{"a":null}`, "响应说明的第 1 项说明必须是字符串"},
		{"#12 object value", `{"a":{"nested":true}}`, "响应说明的第 1 项说明必须是字符串"},
		{"#12 array value", `{"a":[]}`, "响应说明的第 1 项说明必须是字符串"},
		{"#12 non-object notes", `null`, "响应说明必须是对象"},
	} {
		response, result := f.request(t, http.MethodPost, path, json.RawMessage(fmt.Sprintf(base, tc.notes)))
		require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		require.Equal(t, 10001, result.Code)
		var body struct{ Message string }
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		require.Equal(t, tc.message, body.Message)
		t.Logf("%s: HTTP %d %d %s", tc.label, response.Code, result.Code, body.Message)
	}
	boundary := strings.Repeat("界", 300)
	entries[99] = fmt.Sprintf(`%q:%q`, boundary, boundary)
	response, _ := f.request(t, http.MethodPost, path, json.RawMessage(fmt.Sprintf(base, "{"+strings.Join(entries[:100], ",")+"}")))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	t.Logf("#10/#11 300 Unicode characters in key and value, 100 entries: HTTP %d", response.Code)
}

func assertResponseNotesSampleWarning(t *testing.T, f *integrationHTTPFixture, path string) {
	t.Helper()
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	router, err := httpx.NewEngine(httpx.Dependencies{DB: f.database, Redis: f.redis, Log: log})
	require.NoError(t, err)
	require.NoError(t, integration.RegisterAdminRoutes(router, f.identityFixture.service, f.profiles, f.service))
	const input = `{"code":"sample","name":"Sample","method":"GET","path":"/items","response_sample":{"images":[{}, {"url":"fixture-sample-marker"}],"title":null},"response_notes":{"images[].url":"fixture-note-marker","title":"Title","missing":"Missing"}}`
	response, result := integrationRequestRaw(t, router, f.bearer, http.MethodPost, path, []byte(input))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	require.Equal(t, `{"images[].url":"fixture-note-marker","missing":"Missing","title":"Title"}`, responseNotesJSON(t, result.Data))
	warning := strings.TrimSpace(logs.String())
	require.Equal(t, 1, strings.Count(warning, "level=WARN"))
	require.Contains(t, warning, "response note paths missing from sample")
	require.Contains(t, warning, "unmatched_paths=1")
	require.Contains(t, warning, "trace_id="+response.Header().Get("X-Request-Id"))
	require.NotContains(t, warning, "fixture-sample-marker")
	require.NotContains(t, warning, "fixture-note-marker")
	t.Logf("#13 HTTP %d code=%d; %s", response.Code, result.Code, warning)
	logs.Reset()
	withoutSample := `{"code":"no-sample","name":"No sample","method":"GET","path":"/items","response_sample":{},"response_notes":{"missing":"Missing"}}`
	response, _ = integrationRequestRaw(t, router, f.bearer, http.MethodPost, path, []byte(withoutSample))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	require.Empty(t, logs.String())
}

func assertResponseNotesOpenAPI(t *testing.T, doc contractMap) {
	t.Helper()
	schemas := doc["components"].(contractMap)["schemas"].(contractMap)
	input := schemas["EndpointInput"].(contractMap)
	require.NotContains(t, input["required"], "response_notes")
	notes := resolveContract(t, doc, input["properties"].(contractMap)["response_notes"].(contractMap))
	require.Equal(t, "object", notes["type"])
	require.Equal(t, 100, notes["maxProperties"])
	require.Equal(t, contractMap{}, notes["default"])
	require.Equal(t, contractMap{"type": "string", "maxLength": 300}, notes["additionalProperties"])
	endpoint := schemas["Endpoint"].(contractMap)["allOf"].([]any)[1].(contractMap)
	require.Contains(t, endpoint["required"], "response_notes")
}

func responseNotesJSON(t *testing.T, data json.RawMessage) string {
	t.Helper()
	var endpoint struct {
		Notes json.RawMessage `json:"response_notes"`
	}
	require.NoError(t, json.Unmarshal(data, &endpoint))
	return string(endpoint.Notes)
}
