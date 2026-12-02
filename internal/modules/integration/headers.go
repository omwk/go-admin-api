package integration

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

var forbiddenHeaders = map[string]struct{}{
	"host": {}, "content-length": {}, "transfer-encoding": {}, "connection": {},
	"authorization": {}, "cookie": {}, "set-cookie": {},
}

func validateHeaders(headers map[string]string) (map[string]string, error) {
	if len(headers) > 20 {
		return nil, invalidWithMessage("请求头最多允许 20 条")
	}
	validated := make(map[string]string, len(headers))
	seen := make(map[string]string, len(headers))
	for name, value := range headers {
		canonical := http.CanonicalHeaderKey(name)
		lower := strings.ToLower(name)
		switch {
		case len(name) == 0 || len(name) > 64 || !validHeaderToken(name):
			return nil, invalidWithMessage(fmt.Sprintf("请求头名 %q 不符合 RFC token 格式或超过 64 字节", name))
		case strings.ContainsAny(value, "\r\n"):
			return nil, invalidWithMessage(fmt.Sprintf("请求头 %s 的值不能包含 CR 或 LF", name))
		case len(value) > 1024:
			return nil, invalidWithMessage(fmt.Sprintf("请求头 %s 的值不能超过 1024 字节", name))
		case isForbiddenHeader(name):
			return nil, invalidWithMessage(fmt.Sprintf("请求头 %s 不允许自定义", name))
		}
		if previous, exists := seen[lower]; exists {
			return nil, invalidWithMessage(fmt.Sprintf("请求头 %s 与 %s 名称重复", name, previous))
		}
		seen[lower] = name
		validated[canonical] = value
	}
	return validated, nil
}

func validHeaderToken(name string) bool {
	for _, char := range []byte(name) {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", rune(char)) {
			continue
		}
		return false
	}
	return true
}

func isForbiddenHeader(name string) bool {
	_, forbidden := forbiddenHeaders[strings.ToLower(name)]
	return forbidden
}

func cloneHeaders(headers map[string]string) map[string]string {
	cloned := make(map[string]string, len(headers))
	for name, value := range headers {
		cloned[name] = value
	}
	return cloned
}

func headerNames(headers map[string]string) []string {
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func applyHeaders(req *http.Request, integrationHeaders, endpointHeaders map[string]string, hasBody bool) {
	set := func(headers map[string]string) {
		for name, value := range headers {
			canonical := http.CanonicalHeaderKey(name)
			for existing := range req.Header {
				if strings.EqualFold(existing, canonical) {
					delete(req.Header, existing)
				}
			}
			req.Header.Set(canonical, value)
		}
	}
	set(integrationHeaders)
	set(endpointHeaders)
	if hasBody && !hasHeader(req.Header, "Content-Type") {
		req.Header.Set("Content-Type", "application/json")
	}
}

func hasHeader(headers http.Header, name string) bool {
	for existing := range headers {
		if strings.EqualFold(existing, name) {
			return true
		}
	}
	return false
}
