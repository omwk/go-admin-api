package billing

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/omwk/go-admin-api/internal/kernel/errs"
)

// Open creates a zero-balance wallet for an application owned by the actor.
func (s *Service) Open(ctx context.Context, a Actor, app string) (Wallet, error) {
	if _, err := ulid.ParseStrict(app); err != nil {
		return Wallet{}, Invalid()
	}
	var out Wallet
	err := s.store.Transaction(ctx, func(tx context.Context) error {
		var err error
		out, err = s.store.OpenWallet(tx, a, app, s.now().UTC())
		return err
	})
	return out, err
}

// OpenAccount creates or returns an owner's shared wallet.
func (s *Service) OpenAccount(ctx context.Context, a Actor, ownerID int64) (Wallet, error) {
	if ownerID <= 0 {
		return Wallet{}, Invalid()
	}
	var out Wallet
	err := s.store.Transaction(ctx, func(tx context.Context) error {
		var err error
		out, err = s.store.OpenAccount(tx, a, ownerID, s.now().UTC())
		return err
	})
	return out, err
}

// EnsureOwnerWallet reads the caller's wallet and creates it on first access.
func (s *Service) EnsureOwnerWallet(ctx context.Context, actor Actor) (Wallet, error) {
	if actor.TenantID <= 0 || actor.UserID <= 0 {
		return Wallet{}, Invalid()
	}
	wallet, err := s.store.AccountWalletForOwner(ctx, actor)
	if err == nil || errs.From(err).Code != 90101 {
		return wallet, err
	}
	return s.OpenAccount(ctx, actor, actor.UserID)
}

// Wallets lists only the actor's account wallets.
func (s *Service) Wallets(ctx context.Context, a Actor) ([]Wallet, error) {
	return s.store.Wallets(ctx, a)
}

// Txns lists the most recent owned-wallet ledger entries.
func (s *Service) Txns(ctx context.Context, a Actor, id int64) ([]Txn, error) {
	return s.store.Txns(ctx, a, id)
}

// Balance reads the wallet shared by an authenticated application's account.
func (s *Service) Balance(ctx context.Context, tenant int64, app string) (Balance, error) {
	w, err := s.walletForApp(ctx, tenant, app)
	return w.View(), err
}

func (s *Service) walletForApp(ctx context.Context, tenant int64, app string) (Wallet, error) {
	accountID, err := s.store.WalletAccountID(ctx, tenant, app)
	if err != nil {
		return Wallet{}, err
	}
	return s.store.WalletByAccount(ctx, tenant, accountID)
}

// Topup adds funds once per actor-scoped idempotency key and audits the balance change.
func (s *Service) Topup(ctx context.Context, a Actor, id, amount int64, note, key string) (Wallet, error) {
	if amount <= 0 || len(strings.TrimSpace(note)) == 0 || len(note) > 500 || len(key) < 1 || len(key) > 128 {
		return Wallet{}, Invalid()
	}
	var out Wallet
	err := s.store.Transaction(ctx, func(tx context.Context) error {
		before, err := s.store.OwnedWallet(tx, a, id)
		if err != nil {
			return err
		}
		out, err = s.store.Apply(tx, Change{Txn: Txn{TenantID: a.TenantID, WalletID: id, Type: "topup", AmountCents: amount, BalanceDeltaCents: amount,
			IdempotencyKey: "billing:topup:" + strconv.FormatInt(a.TenantID, 10) + ":" + strconv.FormatInt(a.UserID, 10) + ":" + fingerprint(key),
			RequestHash:    fingerprint(id, amount, note), ActorID: a.UserID, Note: note, OccurredAt: s.now().UTC()}, Currency: Currency, RequireActive: true})
		if err != nil {
			return err
		}
		before.BalanceCents, before.FrozenCents = out.BalanceCents-amount, out.FrozenCents
		return s.store.AuditCredit(tx, a, before, out, "billing.wallet.topup")
	})
	return out, err
}

// Mint generates random credentials; only their SHA-256 digests are persisted.
func (s *Service) Mint(ctx context.Context, a Actor, amount int64, count int, expires *time.Time) ([]CodeDelivery, error) {
	if amount <= 0 || count < 1 || count > 100 || expires != nil && !expires.After(s.now()) {
		return nil, Invalid()
	}
	out := make([]CodeDelivery, 0, count)
	err := s.store.Transaction(ctx, func(tx context.Context) error {
		for i := 0; i < count; i++ {
			raw := make([]byte, 32)
			if _, err := rand.Read(raw); err != nil {
				return Unavailable()
			}
			text := base64.RawURLEncoding.EncodeToString(raw)
			clear(raw)
			c := Code{TenantID: a.TenantID, CodeHash: codeHash(text), AmountCents: amount, Currency: Currency, Status: "unused", ExpiresAt: expires, CreatedBy: a.UserID, CreatedAt: s.now().UTC()}
			if err := s.store.InsertCode(tx, &c); err != nil {
				return err
			}
			out = append(out, CodeDelivery{ID: c.ID, Code: text})
		}
		return nil
	})
	return out, err
}

// ListCodes reads a page of recharge code metadata for the actor's tenant.
func (s *Service) ListCodes(ctx context.Context, a Actor, status string, page, size int) (CodePage, error) {
	switch status {
	case "", "unused", "used", "expired":
	default:
		return CodePage{}, Invalid()
	}
	if page < 1 || page > 1000000 || size < 1 || size > 100 {
		return CodePage{}, Invalid()
	}
	list, total, err := s.store.ListCodes(ctx, a.TenantID, status, s.now().UTC(), size, (page-1)*size)
	return CodePage{List: list, Total: total, Page: page, PageSize: size}, err
}

// Redeem atomically consumes a valid credential, adds funds, and appends its ledger entry.
func (s *Service) Redeem(ctx context.Context, tenant int64, app, text string) (Balance, error) {
	return s.redeem(ctx, Actor{TenantID: tenant}, app, text, func(tx context.Context) (Wallet, error) {
		return s.walletForApp(tx, tenant, app)
	})
}

// RedeemAccount credits the authenticated owner's shared account wallet without requiring a Key.
func (s *Service) RedeemAccount(ctx context.Context, actor Actor, text string) (Balance, error) {
	if actor.TenantID <= 0 || actor.UserID <= 0 {
		return Balance{}, Invalid()
	}
	// The legacy redemption attribution column requires a nonempty value for used codes.
	marker := "portal:" + strconv.FormatInt(actor.UserID, 10)
	return s.redeem(ctx, actor, marker, text, func(tx context.Context) (Wallet, error) {
		return s.OpenAccount(tx, actor, actor.UserID)
	})
}

func (s *Service) redeem(ctx context.Context, actor Actor, attribution, text string, wallet func(context.Context) (Wallet, error)) (Balance, error) {
	if len(text) != 43 {
		return Balance{}, InvalidCode()
	}
	var out Wallet
	err := s.store.Transaction(ctx, func(tx context.Context) error {
		now := s.now().UTC()
		code, err := s.store.UseCode(tx, actor.TenantID, attribution, codeHash(text), now)
		if err != nil {
			return err
		}
		w, err := wallet(tx)
		if err != nil {
			return err
		}
		out, err = s.store.Apply(tx, Change{Txn: Txn{TenantID: actor.TenantID, WalletID: w.ID, Type: "topup", AmountCents: code.AmountCents,
			BalanceDeltaCents: code.AmountCents, IdempotencyKey: "billing:code:" + strconv.FormatInt(code.ID, 10),
			RequestHash: fingerprint(actor.TenantID, attribution, code.ID), OccurredAt: now, ActorID: actor.UserID}, Currency: code.Currency, RequireActive: true})
		if err != nil || actor.UserID == 0 {
			return err
		}
		before := out
		before.BalanceCents = out.BalanceCents - code.AmountCents
		return s.store.AuditCredit(tx, actor, before, out, "billing.wallet.topup")
	})
	return out.View(), err
}

func codeHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
