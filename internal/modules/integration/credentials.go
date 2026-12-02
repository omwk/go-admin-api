package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/omwk/go-admin-api/internal/kernel/netguard"
)

func (s *Service) validateInput(ctx context.Context, input Input) (Input, error) {
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 200 || input.RetryMax < 0 || input.RetryMax > 5 || input.QPSLimit < 0 {
		return Input{}, invalid()
	}
	if input.TimeoutMS == 0 {
		input.TimeoutMS = 10000
	}
	if input.TimeoutMS < 1000 || input.TimeoutMS > 60000 {
		return Input{}, invalid()
	}
	if input.Status == "" {
		input.Status = "active"
	}
	if input.Status != "active" && input.Status != "disabled" {
		return Input{}, invalid()
	}
	if _, err := netguard.Validate(ctx, input.BaseURL, s.allowLocal); err != nil {
		return Input{}, invalid()
	}
	credentials, err := validateCredentials(ctx, input.AuthType, input.Credentials, s.allowLocal)
	if err != nil {
		return Input{}, err
	}
	input.Credentials = credentials
	input.Headers, err = validateHeaders(input.Headers)
	if err != nil {
		return Input{}, err
	}
	return input, nil
}

func validateCredentials(ctx context.Context, authType string, values map[string]string, allowLocal bool) (map[string]string, error) {
	fields := map[string][]string{"api_key": {"location", "name", "value"}, "bearer": {"token"}, "basic": {"username", "password"}, "oauth2_client": {"token_url", "client_id", "client_secret", "scope"}}
	if authType == "none" {
		if len(values) > 0 {
			return nil, invalid()
		}
		return nil, nil
	}
	allowed, ok := fields[authType]
	if !ok || values == nil || len(values) > len(allowed) {
		return nil, invalid()
	}
	result := make(map[string]string, len(values))
	for key, value := range values {
		if !contains(allowed, key) || len(value) > 4096 || (key != "scope" && strings.TrimSpace(value) == "") {
			return nil, invalid()
		}
		result[key] = value
	}
	for _, key := range allowed {
		if authType == "oauth2_client" && key == "scope" {
			continue
		}
		if result[key] == "" {
			return nil, invalid()
		}
	}
	if authType == "api_key" && result["location"] != "header" && result["location"] != "query" {
		return nil, invalid()
	}
	if authType == "oauth2_client" {
		if _, err := netguard.Validate(ctx, result["token_url"], allowLocal); err != nil {
			return nil, invalid()
		}
	}
	return result, nil
}

func (s *Service) saveCredentials(ctx context.Context, tenantID, id int64, authType string, values map[string]string, row *Definition) error {
	if s.sealer == nil {
		return unavailable()
	}
	plain, err := json.Marshal(values)
	if err != nil {
		return unavailable()
	}
	defer clear(plain)
	cipher, nonce, version, err := s.sealer.Seal(plain, credentialAAD(tenantID, id))
	if err != nil {
		return unavailable()
	}
	updated, err := s.store.SetCredentials(ctx, tenantID, id, authType, cipher, nonce, version)
	if err != nil {
		return err
	}
	*row = updated
	return nil
}

func (s *Service) openCredentials(row Definition) (map[string]string, error) {
	if row.AuthType == "none" || len(row.AuthCipher) == 0 {
		return nil, nil
	}
	if s.sealer == nil {
		return nil, unavailable()
	}
	plain, err := s.sealer.Open(row.AuthCipher, row.AuthNonce, credentialAAD(row.TenantID, row.ID), row.AuthKeyVersion)
	if err != nil {
		return nil, unavailable()
	}
	defer clear(plain)
	var values map[string]string
	if json.Unmarshal(plain, &values) != nil {
		return nil, unavailable()
	}
	return values, nil
}

func (s *Service) view(row Definition, credentials map[string]string) (View, error) {
	return View{ID: row.ID, Name: row.Name, BaseURL: row.BaseURL, Headers: cloneHeaders(row.Headers), AuthType: row.AuthType, Credentials: mask(row.AuthType, credentials),
		TimeoutMS: row.TimeoutMS, RetryMax: row.RetryMax, QPSLimit: row.QPSLimit, Status: row.Status,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, nil
}

func mask(authType string, values map[string]string) CredentialView {
	view := CredentialView{Type: authType}
	secret := secretValue(authType, values)
	if secret == "" {
		return view
	}
	view.Configured = true
	if len(secret) <= 4 {
		view.Hint = strings.Repeat("*", len(secret))
	} else {
		view.Hint = secret[:3] + "…" + secret[len(secret)-2:]
	}
	return view
}

func secretValue(authType string, values map[string]string) string {
	if values == nil {
		return ""
	}
	key := map[string]string{"api_key": "value", "bearer": "token", "basic": "password", "oauth2_client": "client_secret"}[authType]
	return values[key]
}

func listView(row Definition) ListView {
	return ListView{ID: row.ID, Name: row.Name, BaseURL: row.BaseURL, Headers: cloneHeaders(row.Headers), AuthType: row.AuthType, TimeoutMS: row.TimeoutMS,
		RetryMax: row.RetryMax, QPSLimit: row.QPSLimit, Status: row.Status, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func safeSnapshot(row Definition) map[string]any {
	return map[string]any{"name": row.Name, "base_url": baseURLOrigin(row.BaseURL), "auth_type": row.AuthType, "timeout_ms": row.TimeoutMS,
		"retry_max": row.RetryMax, "qps_limit": row.QPSLimit, "status": row.Status, "headers": headerNames(row.Headers)}
}

func baseURLOrigin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func credentialAAD(tenantID, id int64) string {
	return fmt.Sprintf("integration.auth:%d:%d", tenantID, id)
}

func contains(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
