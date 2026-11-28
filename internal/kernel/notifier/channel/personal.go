package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/omwk/go-admin-api/internal/kernel/netguard"
)

// PersonalTransport sends to a validated user destination, without tenant credentials.
type PersonalTransport struct {
	AllowedHosts map[string][]string
	LookupIP     func(context.Context, string) ([]net.IPAddr, error)
	Transport    http.RoundTripper
}

// ErrPersonalDestinationChanged prevents a completed probe from verifying a replacement URL.
var ErrPersonalDestinationChanged = errors.New("personal destination changed")

// PersonalChannel identifies channels whose destination belongs to the user.
func PersonalChannel(kind string) bool {
	return kind == "webhook" || kind == "bark" || kind == "gotify"
}

// ProviderScope describes a transport's intended audience, independently of enablement.
func ProviderScope(kind string) string {
	if kind == "wecom" || kind == "dingtalk" {
		return "system"
	}
	return "personal"
}

// Validate rejects unsafe URLs and every non-public DNS answer before storage.
func (p *PersonalTransport) Validate(ctx context.Context, kind, raw string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if !PersonalChannel(kind) || len(raw) > 2048 {
		return errors.New("个人渠道地址必须是有效的 HTTPS URL，且不超过 2048 字节")
	}
	u, err := netguard.ValidateWithLookup(ctx, raw, false, p.LookupIP)
	if err != nil {
		return errors.New("个人渠道地址必须是有效的 HTTPS URL，且不超过 2048 字节")
	}
	hosts := p.AllowedHosts[kind]
	if len(hosts) > 0 && !slices.ContainsFunc(hosts, func(host string) bool { return strings.EqualFold(host, u.Hostname()) }) {
		return errors.New("个人渠道主机不在允许列表中")
	}
	return nil
}

func (p *PersonalTransport) dial(ctx context.Context, network, address string) (net.Conn, error) {
	return netguard.DialContext(ctx, network, address, false, p.LookupIP)
}

// Send posts only title/body; redirects, proxies and private network destinations are blocked.
func (p *PersonalTransport) Send(ctx context.Context, kind, endpoint string, m Message) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := p.Validate(ctx, kind, endpoint); err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]string{"title": m.Subject, "body": m.Body})
	if err != nil {
		return errors.New("个人渠道消息编码失败")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return errors.New("个人渠道请求失败")
	}
	req.Header.Set("Content-Type", "application/json")
	transport := p.Transport
	if transport == nil {
		t := &http.Transport{DialContext: p.dial, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second, DisableKeepAlives: true}
		defer t.CloseIdleConnections()
		transport = t
	}
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return errors.New("个人渠道投递失败")
	}
	_, readErr := io.Copy(io.Discard, io.LimitReader(response.Body, 65537))
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil || response.StatusCode < 200 || response.StatusCode >= 300 {
		return errors.New("个人渠道投递失败")
	}
	return nil
}
