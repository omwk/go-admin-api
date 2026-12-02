package integration

import (
	"context"
	"encoding/json"
	"time"
)

// Parameter describes a value accepted by a configured endpoint.
type Parameter struct {
	Name        string `json:"name"`
	In          string `json:"in"`
	Required    bool   `json:"required"`
	Type        string `json:"type"`
	Example     string `json:"example,omitempty"`
	Description string `json:"description,omitempty"`
}

// EndpointInput defines a fixed request shape and its declared parameters.
type EndpointInput struct {
	Code           string            `json:"code"`
	Name           string            `json:"name"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Headers        map[string]string `json:"headers"`
	Parameters     []Parameter       `json:"parameters"`
	BodyTemplate   json.RawMessage   `json:"body_template"`
	ResponseSample json.RawMessage   `json:"response_sample"`
	ResponseNotes  map[string]string `json:"response_notes,omitempty"`
	PaginationMode string            `json:"pagination_mode"`
	CursorPath     string            `json:"cursor_path"`
	OffsetParam    string            `json:"offset_param"`
	Resource       string            `json:"resource"`
	ItemsPath      string            `json:"items_path"`
	ExternalIDPath string            `json:"external_id_path"`
	Status         string            `json:"status"`
}

// Endpoint is a tenant-scoped endpoint definition.
type Endpoint struct {
	ID             int64             `json:"id"`
	IntegrationID  int64             `json:"integration_id"`
	Code           string            `json:"code"`
	Name           string            `json:"name"`
	Method         string            `json:"method"`
	Path           string            `json:"path"`
	Headers        map[string]string `json:"headers"`
	Parameters     []Parameter       `json:"parameters"`
	BodyTemplate   json.RawMessage   `json:"body_template,omitempty"`
	ResponseSample json.RawMessage   `json:"response_sample,omitempty"`
	ResponseNotes  map[string]string `json:"response_notes"`
	PaginationMode string            `json:"pagination_mode"`
	CursorPath     string            `json:"cursor_path,omitempty"`
	OffsetParam    string            `json:"offset_param,omitempty"`
	Resource       string            `json:"resource,omitempty"`
	ItemsPath      string            `json:"items_path,omitempty"`
	ExternalIDPath string            `json:"external_id_path,omitempty"`
	Status         string            `json:"status"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
}

// ProxyInput contains client-supplied values for one declared endpoint call.
type ProxyInput struct {
	TenantID, IntegrationID, EndpointID int64
	TraceID                             string
	PathValues                          map[string]string
	Query                               map[string][]string
	Body                                map[string]any
}

// ProxyResult contains bounded upstream data and metadata only.
type ProxyResult struct {
	StatusCode   int
	Body         []byte
	RequestBytes int
	Failure      string
	Message      string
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
		Method  string            `json:"method"`
		Path    string            `json:"path"`
		Headers map[string]string `json:"headers"`
	} `json:"request"`
}

func (s *Service) SaveEndpoint(ctx context.Context, actor Actor, integrationID, endpointID int64, input EndpointInput) (Endpoint, error) {
	if s.validateActor(actor) != nil || integrationID <= 0 || endpointID < 0 {
		return Endpoint{}, invalid()
	}
	input.BodyTemplate = normalizeTemplate(input.BodyTemplate)
	var err error
	input.Headers, err = validateHeaders(input.Headers)
	if err != nil {
		return Endpoint{}, err
	}
	if err := validateEndpoint(input); err != nil {
		return Endpoint{}, err
	}
	if err := validateResponseNotes(input.ResponseNotes); err != nil {
		return Endpoint{}, err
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
	err = s.store.Transaction(ctx, func(tx context.Context) error {
		if _, err := s.store.Lock(tx, actor.TenantID, integrationID); err != nil {
			return err
		}
		var before Endpoint
		var err error
		if endpointID > 0 {
			before, err = repo.GetEndpoint(tx, actor.TenantID, integrationID, endpointID)
			if err != nil {
				return err
			}
		}
		out, err = repo.SaveEndpoint(tx, actor.TenantID, integrationID, endpointID, input)
		if err != nil {
			return err
		}
		if err := s.store.SyncPlatform(tx, actor.TenantID, integrationID); err != nil {
			return err
		}
		var beforeSnapshot map[string]any
		if endpointID > 0 {
			beforeSnapshot = map[string]any{"headers": headerNames(before.Headers)}
		}
		return s.store.Audit(tx, event(actor, out.ID, action, beforeSnapshot, map[string]any{"integration_id": integrationID, "code": out.Code, "headers": headerNames(out.Headers)}))
	})
	if err != nil {
		return Endpoint{}, err
	}
	warnUnresolvedResponseNotes(ctx, out)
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
