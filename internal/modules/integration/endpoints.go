package integration

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/omwk/go-admin-api/internal/modules/connector"
)

// Parameter describes a value accepted by a configured endpoint.
type Parameter struct {
	Name     string `json:"name"`
	In       string `json:"in"`
	Required bool   `json:"required"`
	Type     string `json:"type"`
}

// EndpointInput defines a fixed request shape and its declared parameters.
type EndpointInput struct {
	Code           string          `json:"code"`
	Name           string          `json:"name"`
	Method         string          `json:"method"`
	Path           string          `json:"path"`
	Parameters     []Parameter     `json:"parameters"`
	BodyTemplate   json.RawMessage `json:"body_template"`
	ResponseSample json.RawMessage `json:"response_sample"`
	PaginationMode string          `json:"pagination_mode"`
	CursorPath     string          `json:"cursor_path"`
	OffsetParam    string          `json:"offset_param"`
	Resource       string          `json:"resource"`
	ItemsPath      string          `json:"items_path"`
	ExternalIDPath string          `json:"external_id_path"`
	Status         string          `json:"status"`
}

// Endpoint is a tenant-scoped endpoint definition.
type Endpoint struct {
	ID             int64           `json:"id"`
	IntegrationID  int64           `json:"integration_id"`
	Code           string          `json:"code"`
	Name           string          `json:"name"`
	Method         string          `json:"method"`
	Path           string          `json:"path"`
	Parameters     []Parameter     `json:"parameters"`
	BodyTemplate   json.RawMessage `json:"body_template,omitempty"`
	ResponseSample json.RawMessage `json:"response_sample,omitempty"`
	PaginationMode string          `json:"pagination_mode"`
	CursorPath     string          `json:"cursor_path,omitempty"`
	OffsetParam    string          `json:"offset_param,omitempty"`
	Resource       string          `json:"resource,omitempty"`
	ItemsPath      string          `json:"items_path,omitempty"`
	ExternalIDPath string          `json:"external_id_path,omitempty"`
	Status         string          `json:"status"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// EndpointRepository owns endpoint persistence and metadata-only call logging.
type EndpointRepository interface {
	ListEndpoints(context.Context, int64, int64) ([]Endpoint, error)
	GetEndpoint(context.Context, int64, int64, int64) (Endpoint, error)
	SaveEndpoint(context.Context, int64, int64, int64, EndpointInput) (Endpoint, error)
	DeleteEndpoint(context.Context, int64, int64, int64) error
	RecordCall(context.Context, CallLog) error
	ListCalls(context.Context, CallFilter) (CallPage, error)
}

// CallLog contains metadata only. Request and response payloads are intentionally absent.
type CallLog struct {
	TenantID      int64
	IntegrationID int64
	EndpointID    int64
	Caller        string
	StatusCode    int
	LatencyMS     int
	RequestBytes  int
	ResponseBytes int
	ErrorCode     string
	TraceID       string
	CalledAt      time.Time
}

// CallFilter specifies tenant-scoped log selection and pagination.
type CallFilter struct {
	TenantID, IntegrationID, EndpointID int64
	Status                              string
	From, To                            time.Time
	Page, PageSize                      int
}

// CallItem is the safe public call-log projection.
type CallItem struct {
	ID              int64     `json:"id"`
	IntegrationName string    `json:"integration_name"`
	EndpointCode    string    `json:"endpoint_code"`
	Caller          string    `json:"caller"`
	StatusCode      int       `json:"status_code"`
	LatencyMS       int       `json:"latency_ms"`
	RequestBytes    int       `json:"req_bytes"`
	ResponseBytes   int       `json:"resp_bytes"`
	ErrorCode       string    `json:"error_code,omitempty"`
	TraceID         string    `json:"trace_id,omitempty"`
	CalledAt        time.Time `json:"called_at"`
}

// CallPage contains paginated call metadata.
type CallPage struct {
	List     []CallItem `json:"list"`
	Total    int64      `json:"total"`
	Page     int        `json:"page"`
	PageSize int        `json:"page_size"`
}

// DebugInput provides values for declared parameters only.
type DebugInput struct {
	Values map[string]any `json:"values"`
}

// DebugResult exposes a bounded response and a path-only request summary.
type DebugResult struct {
	StatusCode   int    `json:"status_code"`
	LatencyMS    int64  `json:"latency_ms"`
	Response     any    `json:"response,omitempty"`
	ResponseText string `json:"response_text,omitempty"`
	Truncated    bool   `json:"truncated"`
	Request      struct {
		Method string `json:"method"`
		Path   string `json:"path"`
	} `json:"request"`
}

func (s *Service) SaveEndpoint(ctx context.Context, actor Actor, integrationID, endpointID int64, input EndpointInput) (Endpoint, error) {
	if s.validateActor(actor) != nil || integrationID <= 0 || endpointID < 0 || validateEndpoint(input) != nil {
		return Endpoint{}, invalid()
	}
	repo, ok := s.store.(EndpointRepository)
	if !ok {
		return Endpoint{}, unavailable()
	}
	action := "integration.endpoint.create"
	if endpointID > 0 {
		action = "integration.endpoint.update"
	}
	var out Endpoint
	err := s.store.Transaction(ctx, func(tx context.Context) error {
		if _, err := s.store.Lock(tx, actor.TenantID, integrationID); err != nil {
			return err
		}
		var err error
		out, err = repo.SaveEndpoint(tx, actor.TenantID, integrationID, endpointID, input)
		if err != nil {
			return err
		}
		if err := s.store.SyncPlatform(tx, actor.TenantID, integrationID); err != nil {
			return err
		}
		return s.store.Audit(tx, event(actor, out.ID, action, nil, map[string]any{"integration_id": integrationID, "code": out.Code}))
	})
	if err != nil {
		return Endpoint{}, err
	}
	return out, nil
}

func (s *Service) ListEndpoints(ctx context.Context, actor Actor, id int64) ([]Endpoint, error) {
	if _, err := s.get(ctx, actor, id); err != nil {
		return nil, err
	}
	repo, ok := s.store.(EndpointRepository)
	if !ok {
		return nil, unavailable()
	}
	return repo.ListEndpoints(ctx, actor.TenantID, id)
}
func (s *Service) GetEndpoint(ctx context.Context, actor Actor, id, eid int64) (Endpoint, error) {
	if _, err := s.get(ctx, actor, id); err != nil {
		return Endpoint{}, err
	}
	repo, ok := s.store.(EndpointRepository)
	if !ok {
		return Endpoint{}, unavailable()
	}
	return repo.GetEndpoint(ctx, actor.TenantID, id, eid)
}
func (s *Service) DeleteEndpoint(ctx context.Context, actor Actor, id, eid int64) error {
	if s.validateActor(actor) != nil || id <= 0 {
		return invalid()
	}
	repo, ok := s.store.(EndpointRepository)
	if !ok {
		return unavailable()
	}
	return s.store.Transaction(ctx, func(tx context.Context) error {
		if _, err := s.store.Lock(tx, actor.TenantID, id); err != nil {
			return err
		}
		if err := repo.DeleteEndpoint(tx, actor.TenantID, id, eid); err != nil {
			return err
		}
		if err := s.store.SyncPlatform(tx, actor.TenantID, id); err != nil {
			return err
		}
		return s.store.Audit(tx, event(actor, eid, "integration.endpoint.delete", nil, map[string]any{"integration_id": id}))
	})
}

// ListCalls returns tenant-scoped logs with bounded date and page ranges.
func (s *Service) ListCalls(ctx context.Context, actor Actor, f CallFilter) (CallPage, error) {
	if s.validateActor(actor) != nil {
		return CallPage{}, invalid()
	}
	now := s.now().UTC()
	if f.From.IsZero() {
		f.From = now.Add(-24 * time.Hour)
	}
	if f.To.IsZero() {
		f.To = now
	}
	if f.From.After(f.To) || f.To.Sub(f.From) > 30*24*time.Hour {
		return CallPage{}, invalid()
	}
	if f.Page == 0 {
		f.Page = 1
	}
	if f.PageSize == 0 {
		f.PageSize = 20
	}
	if f.Page < 1 || f.PageSize < 1 || f.PageSize > 100 || (f.Status != "" && f.Status != "success" && f.Status != "failed") {
		return CallPage{}, invalid()
	}
	repo, ok := s.store.(EndpointRepository)
	if !ok {
		return CallPage{}, unavailable()
	}
	f.TenantID = actor.TenantID
	return repo.ListCalls(ctx, f)
}

func validateEndpoint(in EndpointInput) error {
	if !validEndpointResource(in.Resource) {
		return invalid()
	}
	if strings.TrimSpace(in.Code) == "" || len(in.Code) > 100 || strings.TrimSpace(in.Name) == "" || len(in.Name) > 200 || !strings.HasPrefix(in.Path, "/") || len(in.Path) > 2048 {
		return invalid()
	}
	if strings.ContainsAny(in.Path, "?#\\") {
		return invalid()
	}
	switch in.Method {
	case "GET", "POST", "PUT", "PATCH", "DELETE":
	default:
		return invalid()
	}
	if in.Status == "" {
		in.Status = "active"
	}
	if in.Status != "active" && in.Status != "disabled" {
		return invalid()
	}
	if in.PaginationMode != "" && in.PaginationMode != "none" && in.PaginationMode != "cursor" && in.PaginationMode != "offset" {
		return invalid()
	}
	seen := map[string]bool{}
	for _, p := range in.Parameters {
		if p.Name == "" || seen[p.Name] || (p.In != "path" && p.In != "query" && p.In != "body") || (p.Type != "string" && p.Type != "number" && p.Type != "integer" && p.Type != "boolean") {
			return invalid()
		}
		seen[p.Name] = true
	}
	if len(in.BodyTemplate) > 0 && !json.Valid(in.BodyTemplate) {
		return invalid()
	}
	if len(in.BodyTemplate) > 0 && in.Method != "POST" && in.Method != "PUT" && in.Method != "PATCH" {
		return invalid()
	}
	for _, p := range in.Parameters {
		if p.In == "path" && !strings.Contains(in.Path, "{"+p.Name+"}") {
			return invalid()
		}
		if p.In == "body" && !strings.Contains(string(in.BodyTemplate), "{{"+p.Name+"}}") {
			return invalid()
		}
	}
	if !validPathParameters(in.Path, in.Parameters) {
		return invalid()
	}
	var template any
	if len(in.BodyTemplate) > 0 && (json.Unmarshal(in.BodyTemplate, &template) != nil || !validBodyTemplate(template, in.Parameters)) {
		return invalid()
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
