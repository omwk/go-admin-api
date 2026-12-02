package integration

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/audit"
	kernelcrypto "github.com/omwk/go-admin-api/internal/kernel/crypto"
)

const revealDailyLimit = 20

// Service implements integration definitions and their credential lifecycle.
type Service struct {
	store      Store
	sealer     kernelcrypto.Sealer
	allowLocal bool
	now        func() time.Time
}

// NewService constructs the integration service with environment-specific URL policy.
func NewService(store Store, sealer kernelcrypto.Sealer, allowLocal bool, now func() time.Time) (*Service, error) {
	if store == nil || now == nil {
		return nil, errors.New("integration dependencies are required")
	}
	return &Service{store: store, sealer: sealer, allowLocal: allowLocal, now: now}, nil
}

// Create stores an integration and its encrypted credentials atomically.
func (s *Service) Create(ctx context.Context, actor Actor, input Input) (View, error) {
	if err := s.validateActor(actor); err != nil {
		return View{}, err
	}
	input, err := s.validateInput(ctx, input)
	if err != nil {
		return View{}, err
	}
	var row Definition
	err = s.store.Transaction(ctx, func(tx context.Context) error {
		row = Definition{TenantID: actor.TenantID, Name: input.Name, BaseURL: input.BaseURL, AuthType: input.AuthType,
			Headers:   cloneHeaders(input.Headers),
			TimeoutMS: input.TimeoutMS, RetryMax: input.RetryMax, QPSLimit: input.QPSLimit, Status: input.Status, CreatedBy: actor.UserID}
		if err := s.store.Create(tx, &row); err != nil {
			return err
		}
		if input.AuthType != "none" {
			if err := s.saveCredentials(tx, actor.TenantID, row.ID, input.AuthType, input.Credentials, &row); err != nil {
				return err
			}
		}
		if err := s.store.SyncPlatform(tx, actor.TenantID, row.ID); err != nil {
			return err
		}
		return s.store.Audit(tx, event(actor, row.ID, "integration.create", nil, safeSnapshot(row)))
	})
	if err != nil {
		return View{}, err
	}
	return s.view(row, input.Credentials)
}

// List returns active and disabled definitions without credential projections.
func (s *Service) List(ctx context.Context, actor Actor, page, pageSize int) (Page, error) {
	if s.validateActor(actor) != nil || page <= 0 || pageSize <= 0 || pageSize > 100 {
		return Page{}, invalid()
	}
	rows, total, err := s.store.List(ctx, actor.TenantID, page, pageSize)
	if err != nil {
		return Page{}, err
	}
	out := Page{List: make([]ListView, 0, len(rows)), Total: total, Page: page, PageSize: pageSize}
	for _, row := range rows {
		out.List = append(out.List, listView(row))
	}
	return out, nil
}

// Get returns one tenant-scoped definition and only a masked credential hint.
func (s *Service) Get(ctx context.Context, actor Actor, id int64) (View, error) {
	row, err := s.get(ctx, actor, id)
	if err != nil {
		return View{}, err
	}
	credentials, err := s.openCredentials(row)
	if err != nil {
		return View{}, err
	}
	return s.view(row, credentials)
}

// Update replaces mutable settings and optionally replaces credentials.
func (s *Service) Update(ctx context.Context, actor Actor, id int64, update UpdateInput) (View, error) {
	if s.validateActor(actor) != nil || id <= 0 {
		return View{}, invalid()
	}
	current, err := s.store.Get(ctx, actor.TenantID, id)
	if err != nil {
		return View{}, err
	}
	authType := current.AuthType
	if update.AuthType != nil {
		authType = *update.AuthType
	}
	if authType != current.AuthType && len(update.Credentials) == 0 {
		return View{}, invalid()
	}
	input := Input{Name: update.Name, BaseURL: update.BaseURL, AuthType: authType, Credentials: update.Credentials,
		Headers:   update.Headers,
		TimeoutMS: update.TimeoutMS, RetryMax: update.RetryMax, QPSLimit: update.QPSLimit, Status: update.Status}
	validateCredentialsOnUpdate := len(input.Credentials) > 0 || authType == "none"
	if !validateCredentialsOnUpdate {
		input.AuthType = "none"
	}
	validated, err := s.validateInput(ctx, input)
	if err != nil {
		return View{}, err
	}
	validated.AuthType = authType
	if !validateCredentialsOnUpdate {
		validated.Credentials = nil
	}
	var row Definition
	var credentialValues map[string]string
	err = s.store.Transaction(ctx, func(tx context.Context) error {
		before, err := s.store.Lock(tx, actor.TenantID, id)
		if err != nil {
			return err
		}
		if before.AuthType != current.AuthType {
			return ErrConflict()
		}
		row, err = s.store.Update(tx, actor.TenantID, id, validated)
		if err != nil {
			return err
		}
		if len(validated.Credentials) > 0 {
			if err := s.saveCredentials(tx, actor.TenantID, id, authType, validated.Credentials, &row); err != nil {
				return err
			}
			credentialValues = validated.Credentials
			if err := s.store.Audit(tx, event(actor, id, "integration.credential.update", nil, map[string]any{"auth_type": authType})); err != nil {
				return err
			}
		}
		if err := s.store.SyncPlatform(tx, actor.TenantID, id); err != nil {
			return err
		}
		return s.store.Audit(tx, event(actor, id, "integration.update", safeSnapshot(before), safeSnapshot(row)))
	})
	if err != nil {
		return View{}, err
	}
	if credentialValues == nil {
		credentialValues, err = s.openCredentials(row)
		if err != nil {
			return View{}, err
		}
	}
	return s.view(row, credentialValues)
}

// UpdateCredentials replaces the encrypted authentication configuration.
func (s *Service) UpdateCredentials(ctx context.Context, actor Actor, id int64, values map[string]string) (View, error) {
	if s.validateActor(actor) != nil || id <= 0 {
		return View{}, invalid()
	}
	current, err := s.store.Get(ctx, actor.TenantID, id)
	if err != nil {
		return View{}, err
	}
	if current.AuthType == "none" {
		return View{}, invalid()
	}
	values, err = validateCredentials(ctx, current.AuthType, values, s.allowLocal)
	if err != nil {
		return View{}, err
	}
	var row Definition
	err = s.store.Transaction(ctx, func(tx context.Context) error {
		locked, err := s.store.Lock(tx, actor.TenantID, id)
		if err != nil {
			return err
		}
		if locked.AuthType != current.AuthType {
			return ErrConflict()
		}
		if locked.AuthType == "none" {
			return invalid()
		}
		if err := s.saveCredentials(tx, actor.TenantID, id, locked.AuthType, values, &row); err != nil {
			return err
		}
		return s.store.Audit(tx, event(actor, id, "integration.credential.update", nil, map[string]any{"auth_type": locked.AuthType}))
	})
	if err != nil {
		return View{}, err
	}
	return s.view(row, values)
}

// Reveal returns decrypted credentials only after a daily quota audit commits.
func (s *Service) Reveal(ctx context.Context, actor Actor, id int64) (map[string]string, error) {
	if s.validateActor(actor) != nil || id <= 0 {
		return nil, invalid()
	}
	var row Definition
	err := s.store.Transaction(ctx, func(tx context.Context) error {
		var err error
		row, err = s.store.Lock(tx, actor.TenantID, id)
		if err != nil {
			return err
		}
		if row.AuthType == "none" || len(row.AuthCipher) == 0 {
			return invalid()
		}
		revealEvent := event(actor, id, "integration.credential.reveal", nil, map[string]any{"auth_type": row.AuthType})
		return s.store.RecordReveal(tx, revealEvent, revealDailyLimit)
	})
	if err != nil {
		return nil, err
	}
	return s.openCredentials(row)
}

// Delete marks a definition deleted and writes an audit event atomically.
func (s *Service) Delete(ctx context.Context, actor Actor, id int64) error {
	if s.validateActor(actor) != nil || id <= 0 {
		return invalid()
	}
	return s.store.Transaction(ctx, func(tx context.Context) error {
		row, err := s.store.Lock(tx, actor.TenantID, id)
		if err != nil {
			return err
		}
		hasEndpoints, err := s.store.HasActiveEndpoints(tx, actor.TenantID, id)
		if err != nil {
			return err
		}
		if hasEndpoints {
			return ErrEndpointConflict()
		}
		if err := s.store.SoftDelete(tx, actor.TenantID, id); err != nil {
			return err
		}
		if err := s.store.SyncPlatform(tx, actor.TenantID, id); err != nil {
			return err
		}
		return s.store.Audit(tx, event(actor, id, "integration.delete", safeSnapshot(row), nil))
	})
}

// Test performs one bounded GET against the stored base URL and audits safe metadata.
func (s *Service) Test(ctx context.Context, actor Actor, id int64) (TestResult, error) {
	row, err := s.get(ctx, actor, id)
	if err != nil {
		return TestResult{}, err
	}
	credentials, err := s.openCredentials(row)
	if err != nil {
		return TestResult{}, err
	}
	started := s.now()
	result := s.connect(ctx, row, credentials)
	result.LatencyMS = s.now().Sub(started).Milliseconds()
	auditEvent := event(actor, id, "integration.test", nil, map[string]any{"status_code": result.StatusCode, "error": result.Error})
	if !result.OK {
		audit.Failure(&auditEvent, testError(result.Error))
	}
	if err := s.store.Audit(ctx, auditEvent); err != nil {
		return TestResult{}, err
	}
	return result, nil
}

func (s *Service) get(ctx context.Context, actor Actor, id int64) (Definition, error) {
	if s.validateActor(actor) != nil || id <= 0 {
		return Definition{}, invalid()
	}
	return s.store.Get(ctx, actor.TenantID, id)
}

func (s *Service) validateActor(actor Actor) error {
	if actor.TenantID <= 0 || actor.UserID <= 0 {
		return invalid()
	}
	return nil
}

func event(actor Actor, id int64, action string, before, after map[string]any) audit.Event {
	return audit.Event{TenantID: actor.TenantID, ActorType: "user", ActorID: &actor.UserID, Action: action,
		ResourceType: "integration", ResourceID: strconv.FormatInt(id, 10), Before: before, After: after, Result: "success"}
}
