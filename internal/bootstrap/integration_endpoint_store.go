package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/omwk/go-admin-api/internal/modules/integration"
	"gorm.io/gorm"
)

type endpointRow struct {
	ID             int64
	TenantID       int64
	IntegrationID  int64
	Code           string
	Name           string
	Method         string
	Path           string
	Headers        []byte
	Parameters     []byte
	BodyTemplate   []byte
	ResponseSample []byte
	ResponseNotes  []byte
	PaginationMode string
	CursorPath     string
	OffsetParam    string
	Resource       *string
	ItemsPath      string
	ExternalIDPath string
	Status         string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func endpointFromRow(r endpointRow) (integration.Endpoint, error) {
	var headers map[string]string
	if len(r.Headers) > 0 && json.Unmarshal(r.Headers, &headers) != nil {
		return integration.Endpoint{}, integration.ErrUnavailable()
	}
	notes := map[string]string{}
	if len(r.ResponseNotes) > 0 && json.Unmarshal(r.ResponseNotes, &notes) != nil {
		return integration.Endpoint{}, integration.ErrUnavailable()
	}
	var params []integration.Parameter
	if err := json.Unmarshal(r.Parameters, &params); err != nil {
		return integration.Endpoint{}, integration.ErrUnavailable()
	}
	var resource string
	if r.Resource != nil {
		resource = *r.Resource
	}
	return integration.Endpoint{
		ID: r.ID, IntegrationID: r.IntegrationID, Code: r.Code, Name: r.Name, Method: r.Method, Path: r.Path,
		Parameters: params, Headers: headers, BodyTemplate: r.BodyTemplate, ResponseSample: r.ResponseSample, PaginationMode: r.PaginationMode,
		ResponseNotes: notes,
		CursorPath:    r.CursorPath, OffsetParam: r.OffsetParam, Resource: resource, ItemsPath: r.ItemsPath, ExternalIDPath: r.ExternalIDPath,
		Status: r.Status, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}, nil
}

const endpointColumns = "id,tenant_id,integration_id,code,name,method,path,headers,parameters,body_template,response_sample,response_notes,pagination_mode,cursor_path,offset_param,resource,items_path,external_id_path,status,created_at,updated_at"

// SyncEndpoints loads only enabled synchronization endpoints and their executable configuration.
func (s *integrationStore) SyncEndpoints(ctx context.Context, tenant, id int64) ([]integration.Endpoint, error) {
	q, cancel := s.database.WithContext(ctx)
	defer cancel()
	var rows []endpointRow
	const columns = "id,integration_id,code,method,path,headers,parameters,body_template,pagination_mode,cursor_path,offset_param,resource,items_path,external_id_path,status"
	err := q.Table("integration_endpoint").Select(columns).
		Where("tenant_id=? AND integration_id=? AND status='active' AND resource IS NOT NULL", tenant, id).
		Order("resource").Find(&rows).Error
	if err != nil {
		return nil, integrationDBError(err)
	}
	return integrationEndpoints(rows)
}

func (s *integrationStore) ListEndpoints(ctx context.Context, tenant, id int64) ([]integration.Endpoint, error) {
	q, c := s.database.WithContext(ctx)
	defer c()
	var rows []endpointRow
	err := q.Table("integration_endpoint").Select(endpointColumns).Where("tenant_id=? AND integration_id=? AND status<>'deleted'", tenant, id).Order("created_at DESC,id DESC").Find(&rows).Error
	if err != nil {
		return nil, integrationDBError(err)
	}
	return integrationEndpoints(rows)
}

func integrationEndpoints(rows []endpointRow) ([]integration.Endpoint, error) {
	out := make([]integration.Endpoint, len(rows))
	for i, r := range rows {
		endpoint, err := endpointFromRow(r)
		if err != nil {
			return nil, err
		}
		out[i] = endpoint
	}
	return out, nil
}
func (s *integrationStore) GetEndpoint(ctx context.Context, tenant, id, eid int64) (integration.Endpoint, error) {
	q, c := s.database.WithContext(ctx)
	defer c()
	var r endpointRow
	err := q.Table("integration_endpoint").Select(endpointColumns).Where("tenant_id=? AND integration_id=? AND id=? AND status<>'deleted'", tenant, id, eid).Take(&r).Error
	if err != nil {
		return integration.Endpoint{}, integrationDBError(err)
	}
	return endpointFromRow(r)
}
func (s *integrationStore) SaveEndpoint(ctx context.Context, tenant, id, eid int64, in integration.EndpointInput) (integration.Endpoint, error) {
	q, c := s.database.WithContext(ctx)
	defer c()
	if in.Parameters == nil {
		in.Parameters = []integration.Parameter{}
	}
	params, err := json.Marshal(in.Parameters)
	if err != nil {
		return integration.Endpoint{}, integration.ErrInvalid()
	}
	headers, err := json.Marshal(in.Headers)
	if err != nil {
		return integration.Endpoint{}, integration.ErrInvalid()
	}
	if in.ResponseNotes == nil {
		in.ResponseNotes = map[string]string{}
	}
	notes, err := json.Marshal(in.ResponseNotes)
	if err != nil {
		return integration.Endpoint{}, integration.ErrInvalid()
	}
	row := endpointRow{TenantID: tenant, IntegrationID: id, Code: in.Code, Name: in.Name, Method: in.Method, Path: in.Path, Headers: headers, Parameters: params, BodyTemplate: in.BodyTemplate, ResponseSample: in.ResponseSample, ResponseNotes: notes, PaginationMode: in.PaginationMode, CursorPath: in.CursorPath, OffsetParam: in.OffsetParam, Status: in.Status}
	row.ItemsPath, row.ExternalIDPath = in.ItemsPath, in.ExternalIDPath
	if in.Resource != "" {
		row.Resource = &in.Resource
	}
	if row.Status == "" {
		row.Status = "active"
	}
	if row.PaginationMode == "" {
		row.PaginationMode = "none"
	}
	if eid == 0 {
		err = q.Table("integration_endpoint").Create(&row).Error
	} else {
		result := q.Table("integration_endpoint").Where("tenant_id=? AND integration_id=? AND id=? AND status<>'deleted'", tenant, id, eid).Updates(map[string]any{
			"code": row.Code, "name": row.Name, "method": row.Method, "path": row.Path, "headers": row.Headers, "parameters": row.Parameters,
			"body_template": row.BodyTemplate, "response_sample": row.ResponseSample, "response_notes": row.ResponseNotes, "pagination_mode": row.PaginationMode,
			"cursor_path": row.CursorPath, "offset_param": row.OffsetParam, "resource": row.Resource,
			"items_path": row.ItemsPath, "external_id_path": row.ExternalIDPath, "status": row.Status, "updated_at": gorm.Expr("now()"),
		})
		if e := endpointMutationError(result); e != nil {
			return integration.Endpoint{}, e
		}
		return s.GetEndpoint(ctx, tenant, id, eid)
	}
	if err != nil {
		return integration.Endpoint{}, endpointDBError(err)
	}
	return endpointFromRow(row)
}

func endpointMutationError(result *gorm.DB) error {
	if result.Error != nil {
		return endpointDBError(result.Error)
	}
	if result.RowsAffected != 1 {
		return integration.ErrNotFound()
	}
	return nil
}
func (s *integrationStore) DeleteEndpoint(ctx context.Context, tenant, id, eid int64) error {
	q, c := s.database.WithContext(ctx)
	defer c()
	return integrationMutationError(q.Table("integration_endpoint").Where("tenant_id=? AND integration_id=? AND id=? AND status<>'deleted'", tenant, id, eid).Updates(map[string]any{"status": "deleted", "updated_at": gorm.Expr("now()")}))
}

type callRow struct {
	ID              int64
	TenantID        int64
	IntegrationID   int64
	EndpointID      int64
	Caller          string
	StatusCode      int
	LatencyMS       int
	ReqBytes        int
	RespBytes       int
	ErrorCode       *string
	TraceID         *string
	CalledAt        time.Time
	IntegrationName string
	EndpointCode    string
}

func (s *integrationStore) RecordCall(ctx context.Context, l integration.CallLog) error {
	q, c := s.database.WithContext(ctx)
	defer c()
	row := map[string]any{"tenant_id": l.TenantID, "integration_id": l.IntegrationID, "endpoint_id": l.EndpointID, "caller": l.Caller, "status_code": l.StatusCode, "latency_ms": l.LatencyMS, "req_bytes": l.RequestBytes, "resp_bytes": l.ResponseBytes, "error_code": nullable(l.ErrorCode), "trace_id": nullable(l.TraceID), "called_at": l.CalledAt}
	return integrationDBError(q.Table("integration_call_log").Create(row).Error)
}
func (s *integrationStore) ListCalls(ctx context.Context, f integration.CallFilter) (integration.CallPage, error) {
	q, c := s.database.WithContext(ctx)
	defer c()
	base := q.Table("integration_call_log cl").Joins("JOIN integration i ON i.id=cl.integration_id AND i.tenant_id=cl.tenant_id").Joins("JOIN integration_endpoint e ON e.id=cl.endpoint_id AND e.tenant_id=cl.tenant_id").Where("cl.tenant_id=?", f.TenantID)
	if f.IntegrationID > 0 {
		base = base.Where("cl.integration_id=?", f.IntegrationID)
	}
	if f.EndpointID > 0 {
		base = base.Where("cl.endpoint_id=?", f.EndpointID)
	}
	if f.Status == "success" {
		base = base.Where("cl.status_code>=200 AND cl.status_code<300")
	} else if f.Status == "failed" {
		base = base.Where("(cl.status_code<200 OR cl.status_code>=300)")
	}
	base = base.Where("cl.called_at>=? AND cl.called_at<?", f.From, f.To)
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return integration.CallPage{}, integrationDBError(err)
	}
	var rows []callRow
	cols := "cl.id,cl.tenant_id,cl.integration_id,cl.endpoint_id,cl.caller,cl.status_code,cl.latency_ms,cl.req_bytes,cl.resp_bytes,cl.error_code,cl.trace_id,cl.called_at,i.name AS integration_name,e.code AS endpoint_code"
	if err := base.Select(cols).Order("cl.called_at DESC,cl.id DESC").Offset((f.Page - 1) * f.PageSize).Limit(f.PageSize).Scan(&rows).Error; err != nil {
		return integration.CallPage{}, integrationDBError(err)
	}
	out := integration.CallPage{List: make([]integration.CallItem, 0, len(rows)), Total: total, Page: f.Page, PageSize: f.PageSize}
	for _, r := range rows {
		item := integration.CallItem{ID: r.ID, IntegrationName: r.IntegrationName, EndpointCode: r.EndpointCode, Caller: r.Caller, StatusCode: r.StatusCode, LatencyMS: r.LatencyMS, RequestBytes: r.ReqBytes, ResponseBytes: r.RespBytes, CalledAt: r.CalledAt}
		if r.ErrorCode != nil {
			item.ErrorCode = *r.ErrorCode
		}
		if r.TraceID != nil {
			item.TraceID = *r.TraceID
		}
		out.List = append(out.List, item)
	}
	return out, nil
}
func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func endpointDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return integration.ErrNotFound()
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505", "23503":
			return integration.ErrEndpointConflict()
		case "23514", "22P02":
			return integration.ErrInvalid()
		}
	}
	return integrationUnavailable()
}
