package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/netguard"
)

func (s *Service) connect(ctx context.Context, row Definition, credentials map[string]string) TestResult {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	result := TestResult{}
	if row.AuthType == "oauth2_client" {
		token, err := s.oauthToken(ctx, credentials)
		if err != nil {
			result.Error = networkError(err)
			return result
		}
		credentials = map[string]string{"token": token}
	}
	u, err := url.Parse(row.BaseURL)
	if err != nil {
		result.Error = "invalid_url"
		return result
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, row.BaseURL, nil)
	if err != nil {
		result.Error = "invalid_url"
		return result
	}
	authType := row.AuthType
	if authType == "oauth2_client" {
		authType = "bearer"
	}
	if err := addAuth(request, u, authType, credentials); err != nil {
		result.Error = "invalid_url"
		return result
	}
	client := outboundClient(u, 5*time.Second, s.allowLocal)
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		result.Error = networkError(err)
		return result
	}
	defer response.Body.Close()
	result.StatusCode = response.StatusCode
	result.OK = response.StatusCode < http.StatusBadRequest
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		result.Error = "auth_failed"
	} else if response.StatusCode >= http.StatusBadRequest {
		result.Error = "network_unreachable"
	}
	return result
}

func (s *Service) oauthToken(ctx context.Context, values map[string]string) (string, error) {
	u, err := url.Parse(values["token_url"])
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {values["client_id"]}, "client_secret": {values["client_secret"]}}
	if values["scope"] != "" {
		form.Set("scope", values["scope"])
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := outboundClient(u, 5*time.Second, s.allowLocal)
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return "", errors.New("auth_failed")
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", errors.New("network_unreachable")
	}
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 16384)).Decode(&body); err != nil || body.AccessToken == "" {
		return "", errors.New("auth_failed")
	}
	return body.AccessToken, nil
}

func outboundClient(u *url.URL, timeout time.Duration, allowLocal bool) *http.Client {
	transport := &http.Transport{Proxy: nil, TLSHandshakeTimeout: timeout, ResponseHeaderTimeout: timeout, DisableKeepAlives: true}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		return netguard.DialContextScheme(ctx, network, address, u.Scheme, allowLocal)
	}
	return &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func addAuth(request *http.Request, u *url.URL, authType string, values map[string]string) error {
	switch authType {
	case "none":
	case "api_key":
		if values["location"] == "header" {
			request.Header.Set(values["name"], values["value"])
		} else {
			query := u.Query()
			query.Set(values["name"], values["value"])
			u.RawQuery = query.Encode()
			request.URL.RawQuery = u.RawQuery
		}
	case "bearer":
		request.Header.Set("Authorization", "Bearer "+values["token"])
	case "basic":
		request.SetBasicAuth(values["username"], values["password"])
	default:
		return errors.New("unsupported auth type")
	}
	return nil
}

func networkError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(strings.ToLower(err.Error()), "timeout") {
		return "timeout"
	}
	if err.Error() == "auth_failed" {
		return "auth_failed"
	}
	if strings.Contains(err.Error(), "invalid outbound URL") || strings.Contains(err.Error(), "URL host is not allowed") {
		return "invalid_url"
	}
	return "network_unreachable"
}

func testError(code string) error { return errors.New(code) }
