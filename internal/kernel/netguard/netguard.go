// Package netguard validates and dials outbound HTTP destinations.
package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// LookupFunc resolves a hostname for validation and pinned outbound dialing.
type LookupFunc func(context.Context, string) ([]net.IPAddr, error)

// Validate checks URL syntax, scheme, credentials, fragments and every DNS answer.
func Validate(ctx context.Context, raw string, allowLocal bool) (*url.URL, error) {
	return ValidateWithLookup(ctx, raw, allowLocal, nil)
}

// ValidateWithLookup shares validation rules with callers that inject a resolver.
func ValidateWithLookup(ctx context.Context, raw string, allowLocal bool, lookup LookupFunc) (*url.URL, error) {
	if len(raw) > 2048 || strings.ContainsAny(raw, "\r\n\\") {
		return nil, errors.New("invalid outbound URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("invalid outbound URL")
	}
	if _, err := validateHost(ctx, u, allowLocal, lookup); err != nil {
		return nil, err
	}
	return u, nil
}

func validateHost(ctx context.Context, u *url.URL, allowLocal bool, lookup LookupFunc) ([]net.IPAddr, error) {
	localURL := allowLocal && u.Scheme == "http"
	if u.Scheme != "https" && !localURL {
		return nil, errors.New("outbound URL must use HTTPS")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !localURL && (host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local")) {
		return nil, errors.New("outbound URL host is not allowed")
	}
	if port := u.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value <= 0 || value > 65535 {
			return nil, errors.New("invalid outbound URL port")
		}
	}
	addresses, err := resolve(ctx, u.Hostname(), lookup)
	if err != nil {
		return nil, err
	}
	for _, address := range addresses {
		if address.Zone != "" || localURL && !address.IP.IsLoopback() || !localURL && !publicIP(address.IP) {
			return nil, errors.New("outbound URL host is not allowed")
		}
	}
	return addresses, nil
}

// DialContext re-resolves and pins each connection to validated IP addresses.
func DialContext(ctx context.Context, network, address string, allowLocal bool, lookup LookupFunc) (net.Conn, error) {
	scheme := "https"
	if allowLocal {
		scheme = "http"
	}
	return dialContext(ctx, network, address, scheme, allowLocal, lookup)
}

// DialContextScheme validates the URL scheme and pins the connection to its DNS answers.
func DialContextScheme(ctx context.Context, network, address, scheme string, allowLocal bool) (net.Conn, error) {
	return dialContext(ctx, network, address, scheme, allowLocal, nil)
}

func dialContext(ctx context.Context, network, address, scheme string, allowLocal bool, lookup LookupFunc) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errors.New("outbound connection failed")
	}
	u, err := url.Parse(scheme + "://" + net.JoinHostPort(host, port))
	if err != nil {
		return nil, errors.New("outbound URL is invalid")
	}
	addresses, err := validateHost(ctx, u, allowLocal, lookup)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	for _, candidate := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("outbound connection failed")
}

func resolve(ctx context.Context, host string, lookup LookupFunc) ([]net.IPAddr, error) {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return nil, errors.New("outbound URL host is not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		return []net.IPAddr{{IP: ip}}, nil
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	addresses, err := lookup(ctx, host)
	if err != nil || len(addresses) == 0 {
		return nil, errors.New("outbound URL host lookup failed")
	}
	return addresses, nil
}

func publicIP(ip net.IP) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	address = address.Unmap()
	if address.Is6() && !netip.MustParsePrefix("2000::/3").Contains(address) {
		return false
	}
	for _, prefix := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16"} {
		if netip.MustParsePrefix(prefix).Contains(address) {
			return false
		}
	}
	return true
}
