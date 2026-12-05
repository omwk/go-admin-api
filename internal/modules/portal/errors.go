package portal

import "github.com/omwk/go-admin-api/internal/kernel/errs"

func invalidRequest() error { return errs.New(10001, 400, "请求参数无效") }
