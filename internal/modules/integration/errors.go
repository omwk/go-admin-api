package integration

import (
	"strconv"
	"strings"

	"github.com/omwk/go-admin-api/internal/kernel/errs"
)

func invalid() error     { return ErrInvalid() }
func unavailable() error { return ErrUnavailable() }
func notFound() error    { return ErrNotFound() }

// ErrInvalid returns the generic integration parameter error.
func ErrInvalid() error { return invalidWithMessage("请求参数无效") }

func invalidWithMessage(message string) error { return errs.New(10001, 400, message) }

func requestDecodeError(err error) error {
	// encoding/json does not expose a typed error for unknown fields.
	quoted, ok := strings.CutPrefix(err.Error(), "json: unknown field ")
	if !ok {
		return invalid()
	}
	name, err := strconv.Unquote(quoted)
	if err != nil {
		return invalid()
	}
	remaining := 64
	for offset := range name {
		if remaining == 0 {
			name = name[:offset]
			break
		}
		remaining--
	}
	return invalidWithMessage("请求体包含未知字段：" + name)
}

// ErrUnavailable returns a sanitized integration dependency failure.
func ErrUnavailable() error { return errs.New(10002, 503, "服务暂不可用") }

// ErrNotFound hides both missing and cross-tenant integrations.
func ErrNotFound() error { return errs.New(10003, 404, "接入定义不存在") }

// ErrConflict reports a duplicate name within a tenant.
func ErrConflict() error { return errs.New(10004, 409, "接入名称已存在") }

// ErrEndpointConflict reports an endpoint reference or code conflict.
func ErrEndpointConflict() error { return errs.New(10004, 409, "端点存在引用或编码重复") }

// ErrOAuthDebugUnsupported reports online OAuth client debugging is unavailable.
func ErrOAuthDebugUnsupported() error { return errs.New(10001, 422, "暂不支持在线调试") }
