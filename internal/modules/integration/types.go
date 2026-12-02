package integration

import (
	"context"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/audit"
)

// Definition is the persisted integration record. Credential fields never leave the service.
type Definition struct {
	ID             int64
	TenantID       int64
	Name           string
	BaseURL        string
	Headers        map[string]string
	AuthType       string
	AuthCipher     []byte
	AuthNonce      []byte
	AuthKeyVersion int
	TimeoutMS      int
	RetryMax       int
	QPSLimit       int
	Status         string
	CreatedBy      int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// CredentialView exposes only whether a credential exists and a safe hint.
type CredentialView struct {
	Configured bool   `json:"configured"`
	Type       string `json:"type"`
	Hint       string `json:"hint,omitempty"`
}

// View is the public projection for create and detail responses.
type View struct {
	ID          int64             `json:"id"`
	Name        string            `json:"name"`
	BaseURL     string            `json:"base_url"`
	Headers     map[string]string `json:"headers"`
	AuthType    string            `json:"auth_type"`
	Credentials CredentialView    `json:"credentials"`
	TimeoutMS   int               `json:"timeout_ms"`
	RetryMax    int               `json:"retry_max"`
	QPSLimit    int               `json:"qps_limit"`
	Status      string            `json:"status"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// ListView omits credential details entirely.
type ListView struct {
	ID        int64             `json:"id"`
	Name      string            `json:"name"`
	BaseURL   string            `json:"base_url"`
	Headers   map[string]string `json:"headers"`
	AuthType  string            `json:"auth_type"`
	TimeoutMS int               `json:"timeout_ms"`
	RetryMax  int               `json:"retry_max"`
	QPSLimit  int               `json:"qps_limit"`
	Status    string            `json:"status"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// Page contains tenant-scoped results and pagination metadata.
type Page struct {
	List     []ListView `json:"list"`
	Total    int64      `json:"total"`
	Page     int        `json:"page"`
	PageSize int        `json:"page_size"`
}

// Input defines immutable credentials together with the integration's base settings.
type Input struct {
	Name        string            `json:"name"`
	BaseURL     string            `json:"base_url"`
	Headers     map[string]string `json:"headers"`
	AuthType    string            `json:"auth_type"`
	Credentials map[string]string `json:"credentials"`
	TimeoutMS   int               `json:"timeout_ms"`
	RetryMax    int               `json:"retry_max"`
	QPSLimit    int               `json:"qps_limit"`
	Status      string            `json:"status"`
}

// UpdateInput contains mutable settings and optional auth type replacement.
type UpdateInput struct {
	Name        string            `json:"name"`
	BaseURL     string            `json:"base_url"`
	Headers     map[string]string `json:"headers"`
	AuthType    *string           `json:"auth_type"`
	Credentials map[string]string `json:"credentials"`
	TimeoutMS   int               `json:"timeout_ms"`
	RetryMax    int               `json:"retry_max"`
	QPSLimit    int               `json:"qps_limit"`
	Status      string            `json:"status"`
}

// CredentialInput replaces credentials without changing the authentication type.
type CredentialInput struct {
	Credentials map[string]string `json:"credentials"`
}

// TestResult reports a sanitized connectivity outcome.
type TestResult struct {
	OK         bool   `json:"ok"`
	StatusCode int    `json:"status_code"`
	LatencyMS  int64  `json:"latency_ms"`
	Error      string `json:"error,omitempty"`
}

// Actor identifies the current authenticated administrator.
type Actor struct{ TenantID, UserID int64 }

// Store provides tenant-scoped database operations and transactional audits.
type Store interface {
	Transaction(context.Context, func(context.Context) error) error
	List(context.Context, int64, int, int) ([]Definition, int64, error)
	Get(context.Context, int64, int64) (Definition, error)
	Lock(context.Context, int64, int64) (Definition, error)
	Create(context.Context, *Definition) error
	Update(context.Context, int64, int64, Input) (Definition, error)
	SetCredentials(context.Context, int64, int64, string, []byte, []byte, int) (Definition, error)
	SoftDelete(context.Context, int64, int64) error
	SyncPlatform(context.Context, int64, int64) error
	HasActiveEndpoints(context.Context, int64, int64) (bool, error)
	RecordReveal(context.Context, audit.Event, int) error
	Audit(context.Context, audit.Event) error
}
