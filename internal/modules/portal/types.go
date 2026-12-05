package portal

import (
	"context"
	"time"

	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
)

// Actor identifies the authenticated owner within their tenant.
type Actor struct{ TenantID, UserID int64 }

// Account contains the owner's account and wallet overview.
type Account struct {
	AccountID       int64  `json:"account_id"`
	Name            string `json:"name"`
	Currency        string `json:"currency"`
	Status          string `json:"status"`
	BalanceCents    int64  `json:"balance_cents"`
	FrozenCents     int64  `json:"frozen_cents"`
	MonthSpentCents int64  `json:"month_spent_cents"`
	KeyCount        int64  `json:"key_count"`
}

// WalletTxn projects one entry from the owner's wallet ledger.
type WalletTxn struct {
	Type              string    `json:"type"`
	AmountCents       int64     `json:"amount_cents"`
	BalanceAfterCents int64     `json:"balance_after_cents"`
	CallID            string    `json:"call_id"`
	OccurredAt        time.Time `json:"occurred_at"`
	AppID             string    `json:"app_id"`
}

// TxnPage contains one page of wallet entries and its total.
type TxnPage struct {
	List     []WalletTxn `json:"list"`
	Total    int64       `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"page_size"`
}

// Key contains owner-visible application metadata.
type Key struct {
	ID                     int64      `json:"id"`
	AppID                  string     `json:"app_id"`
	Name                   string     `json:"name"`
	Status                 string     `json:"status"`
	SpendLimitDailyCents   int64      `json:"spend_limit_daily_cents"`
	SpendLimitMonthlyCents int64      `json:"spend_limit_monthly_cents"`
	MonthSpentCents        int64      `json:"month_spent_cents"`
	LastUsedAt             *time.Time `json:"last_used_at"`
	CreatedAt              time.Time  `json:"created_at"`
}

// ListedKey contains an application's metadata and its secret history.
type ListedKey struct {
	Key
	Secrets []KeySecret `json:"secrets" gorm:"-"`
}

// KeySecret contains the owner-visible metadata needed to identify a secret.
type KeySecret struct {
	ID         int64      `json:"id"`
	Prefix     string     `json:"prefix"`
	Status     string     `json:"status"`
	ExpiresAt  *time.Time `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// IssuedKey contains the plaintext returned at issuance and the ID used for revocation.
type IssuedKey struct {
	ID     int64  `json:"id"`
	Secret string `json:"secret"`
	Prefix string `json:"prefix"`
}

// IssuedClient pairs the application record with its first issued secret.
type IssuedClient struct {
	Client Key       `json:"client"`
	Key    IssuedKey `json:"key"`
}

// Usage is the owner-visible projection of a completed call.
type Usage struct {
	ID         int64     `json:"id"`
	RouteCode  string    `json:"route_code"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	StatusCode int       `json:"status_code"`
	LatencyMS  int64     `json:"latency_ms"`
	CostCents  int64     `json:"cost_cents"`
	CalledAt   time.Time `json:"called_at"`
	TraceID    string    `json:"trace_id"`
}

// UsagePage contains one page of calls and its total.
type UsagePage struct {
	List     []Usage `json:"list"`
	Total    int64   `json:"total"`
	Page     int     `json:"page"`
	PageSize int     `json:"page_size"`
}

// UsageSummary aggregates completed calls across the requested window.
type UsageSummary struct {
	TotalCalls   int64   `json:"total_calls"`
	SuccessRate  float64 `json:"success_rate"`
	P95LatencyMS float64 `json:"p95_latency_ms"`
	CostCents    int64   `json:"cost_cents"`
}

// Store provides owner-scoped projections and transaction boundaries.
type Store interface {
	Transaction(context.Context, func(context.Context) error) error
	Account(context.Context, Actor, billing.Wallet) (Account, error)
	WalletTxns(context.Context, Actor, int, int) (TxnPage, error)
	ListKeys(context.Context, Actor, time.Time) ([]ListedKey, error)
	Key(context.Context, Actor, int64, time.Time) (Key, error)
}

// Service coordinates self-service account, Key, and usage operations.
type Service struct {
	store        Store
	money        *billing.Service
	lifecycle    *gateway.Service
	management   gateway.ManagementStore
	observations *gateway.ObservationService
}
