package portal

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/errs"
	"github.com/omwk/go-admin-api/internal/modules/billing"
	"github.com/omwk/go-admin-api/internal/modules/gateway"
)

// NewService connects portal projections to the billing and gateway services.
func NewService(store Store, money *billing.Service, lifecycle *gateway.Service, management gateway.ManagementStore, observations *gateway.ObservationService) (*Service, error) {
	if store == nil || money == nil || lifecycle == nil || management == nil || observations == nil {
		return nil, errors.New("portal dependencies are required")
	}
	return &Service{store: store, money: money, lifecycle: lifecycle, management: management, observations: observations}, nil
}

// Account returns the authenticated owner's billing overview.
func (s *Service) Account(ctx context.Context, actor Actor) (Account, error) {
	wallet, err := s.money.EnsureOwnerWallet(ctx, billing.Actor{TenantID: actor.TenantID, UserID: actor.UserID})
	if err != nil {
		return Account{}, err
	}
	return s.store.Account(ctx, actor, wallet)
}

// EnsureAccount initializes the owner's billing account on first access.
func (s *Service) EnsureAccount(ctx context.Context, actor Actor) error {
	_, err := s.money.EnsureOwnerWallet(ctx, billing.Actor{TenantID: actor.TenantID, UserID: actor.UserID})
	return err
}

// WalletTxns pages the owner's wallet ledger.
func (s *Service) WalletTxns(ctx context.Context, actor Actor, page, size int) (TxnPage, error) {
	if page == 0 {
		page = 1
	}
	if size == 0 {
		size = 20
	}
	if page < 1 || page > 1000000 || size < 1 || size > 100 {
		return TxnPage{}, gateway.Invalid()
	}
	return s.store.WalletTxns(ctx, actor, page, size)
}

// Redeem credits the owner's wallet and returns a uniform invalid-code error.
func (s *Service) Redeem(ctx context.Context, actor Actor, code string) (billing.Balance, error) {
	if len(strings.TrimSpace(code)) != 43 {
		return billing.Balance{}, errs.New(90301, 400, "兑换码无效")
	}
	out, err := s.money.RedeemAccount(ctx, billing.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, code)
	if err != nil && errs.From(err).Code == 90301 {
		return billing.Balance{}, errs.New(90301, 400, "兑换码无效")
	}
	return out, err
}

// Keys lists application and secret metadata for the authenticated owner.
func (s *Service) Keys(ctx context.Context, actor Actor) ([]ListedKey, error) {
	return s.store.ListKeys(ctx, actor, time.Now().UTC())
}

// Key reads one application owned by the caller.
func (s *Service) Key(ctx context.Context, actor Actor, id int64) (Key, error) {
	if _, err := s.requireOwnedClient(ctx, actor, id); err != nil {
		return Key{}, err
	}
	return s.store.Key(ctx, actor, id, time.Now().UTC())
}

// CreateKey issues an application and its first secret for the caller.
func (s *Service) CreateKey(ctx context.Context, actor Actor, name string, whitelist []string) (IssuedClient, error) {
	client, issued, err := s.lifecycle.CreateSelfService(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, name, whitelist)
	if err != nil {
		return IssuedClient{}, err
	}
	return IssuedClient{Client: keyFromClient(client), Key: IssuedKey{ID: issued.ID, Secret: issued.Secret, Prefix: issued.SecretPrefix}}, nil
}

// UpdateKey changes an owned application's status and spending limits.
func (s *Service) UpdateKey(ctx context.Context, actor Actor, id int64, status *string, daily, monthly *int64) (Key, error) {
	client, err := s.requireOwnedClient(ctx, actor, id)
	if err != nil {
		return Key{}, err
	}
	update, err := gateway.ValidateClientUpdate(gateway.ClientUpdate{Status: status, SpendLimitDailyCents: daily, SpendLimitMonthlyCents: monthly}, client.Version)
	if err != nil {
		return Key{}, err
	}
	var out Key
	owner := gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}
	err = s.store.Transaction(ctx, func(tx context.Context) error {
		if status != nil && *status == "active" && client.Status != "active" {
			if err := s.lifecycle.CheckSelfServiceCapacity(tx, owner); err != nil {
				return err
			}
		}
		if _, err := s.management.UpdateClient(tx, owner, id, update, client.Version); err != nil {
			return err
		}
		var err error
		out, err = s.store.Key(tx, actor, id, time.Now().UTC())
		return err
	})
	return out, err
}

// RotateKey issues a replacement secret for the caller's application.
func (s *Service) RotateKey(ctx context.Context, actor Actor, id int64) (IssuedKey, error) {
	if _, err := s.requireOwnedClient(ctx, actor, id); err != nil {
		return IssuedKey{}, err
	}
	issued, err := s.lifecycle.Rotate(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, id, 24*time.Hour)
	if err != nil {
		return IssuedKey{}, err
	}
	return IssuedKey{ID: issued.ID, Secret: issued.Secret, Prefix: issued.SecretPrefix}, nil
}

// RevokeKeySecret revokes one secret belonging to an owned application.
func (s *Service) RevokeKeySecret(ctx context.Context, actor Actor, id, secretID int64) error {
	if _, err := s.requireOwnedClient(ctx, actor, id); err != nil {
		return err
	}
	return s.lifecycle.Revoke(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, id, secretID)
}

// Usage lists the caller's completed gateway calls.
func (s *Service) Usage(ctx context.Context, actor Actor, values url.Values) (UsagePage, error) {
	page, err := s.observations.PortalCalls(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, values)
	if err != nil {
		return UsagePage{}, err
	}
	out := UsagePage{List: make([]Usage, 0, len(page.List)), Total: page.Total, Page: page.Page, PageSize: page.PageSize}
	for _, call := range page.List {
		out.List = append(out.List, Usage{ID: call.ID, RouteCode: call.RouteCode, Method: call.Method, Path: call.Path,
			StatusCode: call.StatusCode, LatencyMS: call.LatencyMS, CostCents: call.CostCents, CalledAt: call.CalledAt.UTC(), TraceID: call.TraceID})
	}
	return out, nil
}

// UsageSummary aggregates the same owner-scoped calls as Usage.
func (s *Service) UsageSummary(ctx context.Context, actor Actor, values url.Values) (UsageSummary, error) {
	summary, err := s.observations.PortalSummary(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, values)
	if err != nil {
		return UsageSummary{}, err
	}
	out := UsageSummary{TotalCalls: summary.TotalCalls}
	if len(summary.Items) > 0 {
		out.SuccessRate = summary.Items[0].SuccessRate
		out.P95LatencyMS = summary.Items[0].P95LatencyMS
		out.CostCents = summary.Items[0].CostCents
	}
	return out, nil
}

func (s *Service) requireOwnedClient(ctx context.Context, actor Actor, id int64) (gateway.ClientInfo, error) {
	if id <= 0 {
		return gateway.ClientInfo{}, gateway.Invalid()
	}
	return s.management.GetClient(ctx, gateway.Actor{TenantID: actor.TenantID, UserID: actor.UserID}, id)
}

func keyFromClient(client gateway.Client) Key {
	return Key{ID: client.ID, AppID: client.AppID, Name: client.Name, Status: client.Status,
		SpendLimitDailyCents: client.SpendLimitDailyCents, SpendLimitMonthlyCents: client.SpendLimitMonthlyCents,
		CreatedAt: client.CreatedAt.UTC()}
}
