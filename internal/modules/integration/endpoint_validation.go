package integration

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/omwk/go-admin-api/internal/modules/connector"
)

func normalizeTemplate(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	switch string(trimmed) {
	case "", "null", `""`, "{}", "[]":
		return nil
	}
	if len(trimmed) > 2 {
		first, last := trimmed[0], trimmed[len(trimmed)-1]
		if ((first == '{' && last == '}') || (first == '[' && last == ']')) && len(bytes.TrimSpace(trimmed[1:len(trimmed)-1])) == 0 {
			return nil
		}
	}
	return raw
}

func validateEndpoint(in EndpointInput) error {
	if err := validateEndpointSettings(in); err != nil {
		return err
	}
	seen := make(map[string]bool, len(in.Parameters))
	for _, p := range in.Parameters {
		if seen[p.Name] {
			return invalidWithMessage(fmt.Sprintf("参数名 %s 重复", p.Name))
		}
		if err := validateEndpointParameter(p); err != nil {
			return err
		}
		seen[p.Name] = true
	}
	return validateEndpointTemplate(in)
}

func validateEndpointSettings(in EndpointInput) error {
	switch {
	case !validEndpointResource(in.Resource):
		return invalidWithMessage("端点资源类型无效")
	case strings.TrimSpace(in.Code) == "" || len(in.Code) > 100:
		return invalidWithMessage("端点编码必填，且不能超过 100 字节")
	case strings.TrimSpace(in.Name) == "" || len(in.Name) > 200:
		return invalidWithMessage("端点名称必填，且不能超过 200 字节")
	case !strings.HasPrefix(in.Path, "/") || strings.ContainsAny(in.Path, "?#\\"):
		return invalidWithMessage(`路径必须以 / 开头且不能包含 ? # \`)
	case len(in.Path) > 2048:
		return invalidWithMessage("路径不能超过 2048 字节")
	}
	switch in.Method {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return invalidWithMessage("请求方法必须是 GET、POST、PUT、PATCH 或 DELETE")
	}
	return validateEndpointStatusAndPagination(in)
}

func validateEndpointStatusAndPagination(in EndpointInput) error {
	switch in.Status {
	case "", "active", "disabled":
	default:
		return invalidWithMessage("端点状态必须是 active 或 disabled")
	}
	switch in.PaginationMode {
	case "", "none", "offset":
	case "cursor":
		if strings.TrimSpace(in.CursorPath) == "" {
			return invalidWithMessage("分页方式为 cursor 时必须填写 cursor_path")
		}
	default:
		return invalidWithMessage("分页方式必须是 none、cursor 或 offset")
	}
	return nil
}

func validateEndpointParameter(p Parameter) error {
	if p.Name == "" {
		return invalidWithMessage("参数名不能为空")
	}
	switch p.In {
	case "path", "query", "body":
	default:
		return invalidWithMessage(fmt.Sprintf("参数 %s 的位置必须是 path、query 或 body", p.Name))
	}
	switch p.Type {
	case "string", "number", "integer", "boolean":
	default:
		return invalidWithMessage(fmt.Sprintf("参数 %s 的类型必须是 string、number、integer 或 boolean", p.Name))
	}
	if utf8.RuneCountInString(p.Example) > 500 {
		return invalidWithMessage(fmt.Sprintf("参数 %s 的 example 不能超过 500 字符", p.Name))
	}
	if utf8.RuneCountInString(p.Description) > 200 {
		return invalidWithMessage(fmt.Sprintf("参数 %s 的 description 不能超过 200 字符", p.Name))
	}
	return nil
}

func validateEndpointTemplate(in EndpointInput) error {
	var template any
	if len(in.BodyTemplate) > 0 {
		if json.Unmarshal(in.BodyTemplate, &template) != nil {
			return invalidWithMessage("body 模板必须是有效的 JSON")
		}
		switch in.Method {
		case "POST", "PUT", "PATCH":
		default:
			return invalidWithMessage(in.Method + " 请求不支持 body 模板")
		}
	}
	body := string(in.BodyTemplate)
	for _, p := range in.Parameters {
		if p.In == "path" && !strings.Contains(in.Path, "{"+p.Name+"}") {
			return invalidWithMessage(fmt.Sprintf("参数 %s 声明为 path，但路径 %s 中缺少 {%s}", p.Name, in.Path, p.Name))
		}
		if p.In == "body" && !strings.Contains(body, "{{"+p.Name+"}}") {
			return invalidWithMessage(fmt.Sprintf("参数 %s 声明为 body，但 body 模板中缺少 {{%s}}", p.Name, p.Name))
		}
	}
	if !validPathParameters(in.Path, in.Parameters) {
		return invalidWithMessage("路径占位符必须匹配声明的 path 参数")
	}
	if !validBodyTemplate(template, in.Parameters) {
		return invalidWithMessage("body 模板占位符必须匹配声明的 body 参数，并占据完整的 JSON 值")
	}
	return nil
}

func validEndpointResource(resource string) bool {
	switch connector.ResourceType(resource) {
	case "", connector.ResourceProduct, connector.ResourceOrder, connector.ResourceInventory, connector.ResourceCategory:
		return true
	default:
		return false
	}
}

func validPathParameters(path string, parameters []Parameter) bool {
	for _, p := range parameters {
		if p.In == "path" && (strings.ContainsAny(p.Name, "{}") || strings.ContainsAny(p.Name, "/?#")) {
			return false
		}
	}
	for rest := path; strings.Contains(rest, "{"); {
		start := strings.Index(rest, "{")
		rest = rest[start+1:]
		end := strings.Index(rest, "}")
		if end < 0 {
			return false
		}
		name := rest[:end]
		found := false
		for _, p := range parameters {
			if p.In == "path" && p.Name == name {
				found = true
				break
			}
		}
		if !found {
			return false
		}
		rest = rest[end+1:]
	}
	return !strings.Contains(path, "}") || strings.Count(path, "}") == strings.Count(path, "{")
}

func validBodyTemplate(node any, parameters []Parameter) bool {
	switch value := node.(type) {
	case string:
		if strings.Contains(value, "{{") || strings.Contains(value, "}}") {
			if !strings.HasPrefix(value, "{{") || !strings.HasSuffix(value, "}}") || strings.Count(value, "{{") != 1 || strings.Count(value, "}}") != 1 {
				return false
			}
			name := strings.TrimSuffix(strings.TrimPrefix(value, "{{"), "}}")
			for _, parameter := range parameters {
				if parameter.Name == name && parameter.In == "body" {
					return true
				}
			}
			return false
		}
	case []any:
		for _, item := range value {
			if !validBodyTemplate(item, parameters) {
				return false
			}
		}
	case map[string]any:
		for _, item := range value {
			if !validBodyTemplate(item, parameters) {
				return false
			}
		}
	}
	return true
}
