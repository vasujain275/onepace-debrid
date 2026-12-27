package debrid

import (
	"slices"
	"strings"
	"sync"
)

// Registry maps normalized provider IDs to Provider implementations.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]Provider
	order     []string
}

// NewRegistry returns a Registry populated with providers.
func NewRegistry(providers ...Provider) *Registry {
	r := &Registry{
		providers: make(map[string]Provider, len(providers)),
	}
	for _, p := range providers {
		r.Register(p)
	}
	return r
}

// Register adds or replaces a provider keyed by its normalized Name().
func (r *Registry) Register(p Provider) {
	if p == nil {
		return
	}
	id := strings.ToLower(strings.TrimSpace(p.Name()))
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[id]; !exists {
		r.order = append(r.order, id)
	}
	r.providers[id] = p
}

// Get returns the provider registered for id.
func (r *Registry) Get(id string) (Provider, bool) {
	if r == nil {
		return nil, false
	}
	norm := strings.ToLower(strings.TrimSpace(id))
	if norm == "" {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[norm]
	return p, ok
}

// All returns all registered providers in registration order.
func (r *Registry) All() []Provider {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Provider, 0, len(r.order))
	for _, id := range r.order {
		if p, ok := r.providers[id]; ok {
			out = append(out, p)
		}
	}
	return slices.Clone(out)
}
