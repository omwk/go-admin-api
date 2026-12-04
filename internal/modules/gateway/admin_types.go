package gateway

import (
	"context"
	"net/netip"
	"strings"
	"time"
)

// ClientInfo is the management projection without key material.
type ClientInfo struct {
	ID                     int64    `json:"id"`
	AppID                  string   `json:"app_id"`
	Name                   string   `json:"name"`
	OwnerUserID            int64    `json:"owner_user_id"`
	AccountID              int64    `json:"account_id"`
	SpendLimitDailyCents   int64    `json:"spend_limit_daily_cents"`
	SpendLimitMonthlyCents int64    `json:"spend_limit_monthly_cents"`
	Status                 string   `json:"status"`
	Version                int      `json:"version"`
	IPWhitelist            []string `json:"ip_whitelist"`
}

// ClientUpdate contains the mutable client fields supplied by an administrator.
type ClientUpdate struct {
	Name                   *string
	IPWhitelist            *[]string
	Status                 *string
	SpendLimitDailyCents   *int64
	SpendLimitMonthlyCents *int64
}

// RouteGrantInfo is the management projection for one client route grant.
type RouteGrantInfo struct {
	ID           int64      `json:"id"`
	RouteID      int64      `json:"route_id"`
	RouteCode    string     `json:"route_code"`
	RouteName    string     `json:"route_name"`
	Method       string     `json:"method"`
	Path         string     `json:"path"`
	Status       string     `json:"status"`
	QuotaDaily   int64      `json:"quota_daily"`
	QuotaMonthly int64      `json:"quota_monthly"`
	GrantedAt    time.Time  `json:"granted_at"`
	ExpiresAt    *time.Time `json:"expires_at"`
	Version      int        `json:"version"`
}

// SecretInfo deliberately excludes ciphertext, fingerprint and plaintext.
type SecretInfo struct {
	ID           int64      `json:"id"`
	SecretPrefix string     `json:"secret_prefix"`
	Status       string     `json:"status"`
	Revealable   bool       `json:"revealable"`
	ExpiresAt    *time.Time `json:"expires_at"`
	LastUsedAt   *time.Time `json:"last_used_at"`
}

// RevealedSecret is the response of the audited secret reveal operation.
type RevealedSecret struct {
	Secret    string     `json:"secret"`
	Prefix    string     `json:"prefix"`
	ExpiresAt *time.Time `json:"expires_at"`
}

// ManagementStore applies tenant/owner predicates before management operations.
type ManagementStore interface {
	ListClients(context.Context, Actor) ([]ClientInfo, error)
	GetClient(context.Context, Actor, int64) (ClientInfo, error)
	UpdateClient(context.Context, Actor, int64, ClientUpdate, int) (ClientInfo, error)
	ListRoutes(context.Context, Actor) ([]Route, error)
	ListGrants(context.Context, Actor, int64) ([]RouteGrantInfo, error)
	SaveRoute(context.Context, Actor, Route) (Route, error)
	GrantRoute(context.Context, Actor, int64, int64, string, *time.Time, QuotaLimits) error
	RevokeGrant(context.Context, Actor, int64, int64) error
}

// NormalizeIPWhitelist validates and canonicalizes IP addresses and CIDR prefixes.
func NormalizeIPWhitelist(values []string) ([]string, error) {
	if len(values) > 100 {
		return nil, Invalid()
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if address, err := netip.ParseAddr(value); err == nil {
			out = append(out, address.Unmap().String())
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return nil, Invalid()
		}
		prefix = prefix.Masked()
		if prefix.Bits() == 0 {
			return nil, Invalid()
		}
		out = append(out, prefix.String())
	}
	return out, nil
}

// ValidateClientUpdate checks the mutable fields and normalizes a supplied whitelist.
func ValidateClientUpdate(update ClientUpdate, version int) (ClientUpdate, error) {
	if version <= 0 || update.Name == nil && update.IPWhitelist == nil && update.Status == nil && update.SpendLimitDailyCents == nil && update.SpendLimitMonthlyCents == nil {
		return ClientUpdate{}, Invalid()
	}
	if update.Name != nil {
		name := strings.TrimSpace(*update.Name)
		if name == "" || len(name) > 200 {
			return ClientUpdate{}, Invalid()
		}
		update.Name = &name
	}
	if update.IPWhitelist != nil {
		whitelist, err := NormalizeIPWhitelist(*update.IPWhitelist)
		if err != nil {
			return ClientUpdate{}, err
		}
		update.IPWhitelist = &whitelist
	}
	if update.Status != nil && *update.Status != "active" && *update.Status != "suspended" {
		return ClientUpdate{}, Invalid()
	}
	if update.SpendLimitDailyCents != nil && *update.SpendLimitDailyCents < 0 || update.SpendLimitMonthlyCents != nil && *update.SpendLimitMonthlyCents < 0 {
		return ClientUpdate{}, Invalid()
	}
	return update, nil
}

// ClientView constructs the management DTO explicitly.
func ClientView(c Client) ClientInfo {
	accountID := int64(0)
	if c.AccountID != nil {
		accountID = *c.AccountID
	}
	return ClientInfo{ID: c.ID, AppID: c.AppID, Name: c.Name, OwnerUserID: c.OwnerUserID, AccountID: accountID, SpendLimitDailyCents: c.SpendLimitDailyCents, SpendLimitMonthlyCents: c.SpendLimitMonthlyCents, Status: c.Status, Version: c.Version, IPWhitelist: append([]string{}, c.IPWhitelist...)}
}
