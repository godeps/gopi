package ai

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"sync"
)

// CredentialResolver is invoked only when a client is explicitly resolved.
// Provider metadata and model listings never include the returned credential.
type CredentialResolver func(context.Context, string) (string, error)

type ProviderConfig struct {
	ID         string
	Protocol   RouterType
	BaseURL    string
	HTTPClient *http.Client
	Credential CredentialResolver
}
type Model struct {
	ID            string
	ProviderID    string
	Name          string
	ContextWindow int
	InputLimit    int
	MaxTokens     int
	ImageEnabled  bool
	Think         ThinkConfig
}
type Catalog struct {
	mu        sync.RWMutex
	providers map[string]ProviderConfig
	models    map[string]Model
}

func NewCatalog() *Catalog {
	return &Catalog{providers: map[string]ProviderConfig{}, models: map[string]Model{}}
}

func (c *Catalog) RegisterProvider(p ProviderConfig) error {
	if strings.TrimSpace(p.ID) == "" {
		return errors.New("provider ID required")
	}
	if _, err := New(Config{Model: ModelConfig{Name: "validation", BaseURL: p.BaseURL, API: p.Protocol}, HTTPClient: p.HTTPClient}); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.providers[p.ID]; ok {
		return errors.New("provider already registered")
	}
	c.providers[p.ID] = p
	return nil
}
func (c *Catalog) RegisterModel(m Model) error {
	if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Name) == "" || m.ContextWindow < 0 || m.InputLimit < 0 || m.MaxTokens < 0 {
		return errors.New("invalid model metadata")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.providers[m.ProviderID]; !ok {
		return errors.New("provider not registered")
	}
	if _, ok := c.models[m.ID]; ok {
		return errors.New("model already registered")
	}
	c.models[m.ID] = m
	return nil
}
func (c *Catalog) Models() []Model {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Model, 0, len(c.models))
	for _, m := range c.models {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
func (c *Catalog) Client(ctx context.Context, id string) (*Client, error) {
	c.mu.RLock()
	m, ok := c.models[id]
	p := c.providers[m.ProviderID]
	c.mu.RUnlock()
	if !ok {
		return nil, errors.New("model not registered")
	}
	var key string
	if p.Credential != nil {
		var err error
		key, err = p.Credential(ctx, m.ID)
		if err != nil {
			return nil, errors.New("model credential resolution failed")
		}
	}
	return New(Config{HTTPClient: p.HTTPClient, Model: ModelConfig{Name: m.Name, API: p.Protocol, BaseURL: p.BaseURL, APIKey: key, ContextWindow: m.ContextWindow, InputLimit: m.InputLimit, MaxTokens: m.MaxTokens, ImageEnabled: m.ImageEnabled, Think: m.Think}})
}
