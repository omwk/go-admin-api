package connector

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
)

// IntegrationPrefix marks platform codes backed by an integration definition.
const IntegrationPrefix = "integration:"

// IsIntegration reports whether a platform code belongs to an integration.
func IsIntegration(code string) bool { return strings.HasPrefix(code, IntegrationPrefix) }

// Resolver looks up a platform for the current context on a static miss.
type Resolver interface {
	Resolve(context.Context, string) (Platform, bool, error)
}

// Registry stores static adapters and an optional dynamic resolver.
type Registry struct {
	mu    sync.RWMutex
	items map[string]Platform
	next  Resolver
}

// NewRegistry creates an empty adapter registry.
func NewRegistry() *Registry { return &Registry{items: make(map[string]Platform)} }

// Register rejects empty or duplicate platform codes.
func (r *Registry) Register(platform Platform) error {
	if r == nil || platform == nil || platform.Code() == "" {
		return errors.New("platform and code are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.items[platform.Code()]; ok {
		return errors.New("platform already registered")
	}
	r.items[platform.Code()] = platform
	return nil
}

// Get returns a registered adapter.
func (r *Registry) Get(code string) (Platform, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	platform, ok := r.items[code]
	return platform, ok
}

// WithResolver installs the dynamic resolver used by Resolve.
func (r *Registry) WithResolver(next Resolver) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next = next
}

// Resolve looks up a static adapter first and calls the resolver without holding the lock.
func (r *Registry) Resolve(ctx context.Context, code string) (Platform, bool, error) {
	r.mu.RLock()
	platform, ok := r.items[code]
	next := r.next
	r.mu.RUnlock()
	if ok || next == nil {
		return platform, ok, nil
	}
	return next.Resolve(ctx, code)
}

// List returns platform codes in deterministic order.
func (r *Registry) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	codes := make([]string, 0, len(r.items))
	for code := range r.items {
		codes = append(codes, code)
	}
	sort.Strings(codes)
	return codes
}
