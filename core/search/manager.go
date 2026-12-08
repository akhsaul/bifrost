package search

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bytedance/sonic"
	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
)

// Store is the persistence interface satisfied by configstore.RDBConfigStore.
type Store interface {
	ListSearchProviders(ctx context.Context) ([]*schemas.SearchProviderConfig, error)
	GetSearchProvider(ctx context.Context, name string) (*schemas.SearchProviderConfig, error)
	CreateSearchProvider(ctx context.Context, cfg *schemas.SearchProviderConfig) error
	UpdateSearchProvider(ctx context.Context, cfg *schemas.SearchProviderConfig) error
	DeleteSearchProvider(ctx context.Context, name string) error

	ListSearchRoutingRules(ctx context.Context) ([]schemas.SearchRoutingRule, error)
	GetSearchRoutingRule(ctx context.Context, id string) (*schemas.SearchRoutingRule, error)
	CreateSearchRoutingRule(ctx context.Context, rule *schemas.SearchRoutingRule) error
	UpdateSearchRoutingRule(ctx context.Context, rule *schemas.SearchRoutingRule) error
	DeleteSearchRoutingRule(ctx context.Context, id string) error
}

var (
	ErrStoreDisabled   = errors.New("config store is disabled: search configuration cannot be persisted")
	ErrInvalidConfig   = errors.New("invalid search configuration")
	ErrProviderMissing = errors.New("search provider not found")
	ErrRuleMissing     = errors.New("search routing rule not found")
)

type providerRuntime struct {
	mu     sync.Mutex
	config *schemas.SearchProviderConfig
}

// allowAndRollWindows checks whether the provider has remaining budget and rate limit,
// rolling reset windows forward if elapsed.
func (p *providerRuntime) allowAndRollWindows(now time.Time) (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.config.EnabledValue() {
		return false, "provider is disabled"
	}
	if b := p.config.Budget; b != nil && b.MaxLimit > 0 {
		win, err := parseResetWindow(b.ResetDuration)
		if err == nil && win > 0 {
			if b.LastReset.IsZero() {
				b.LastReset = now
			} else if now.Sub(b.LastReset) >= win {
				b.CurrentUsage = 0
				b.LastReset = now
			}
		}
		if b.CurrentUsage >= b.MaxLimit {
			return false, fmt.Sprintf("budget exceeded (%.4f / %.4f USD)", b.CurrentUsage, b.MaxLimit)
		}
	}
	if rl := p.config.RateLimit; rl != nil && rl.RequestMaxLimit > 0 {
		win, err := parseResetWindow(rl.RequestResetDuration)
		if err == nil && win > 0 {
			if rl.RequestLastReset.IsZero() {
				rl.RequestLastReset = now
			} else if now.Sub(rl.RequestLastReset) >= win {
				rl.RequestCurrentUsage = 0
				rl.RequestLastReset = now
			}
		}
		if rl.RequestCurrentUsage >= rl.RequestMaxLimit {
			return false, fmt.Sprintf("rate limit exceeded (%d / %d requests)", rl.RequestCurrentUsage, rl.RequestMaxLimit)
		}
	}
	return true, ""
}

func (p *providerRuntime) recordUsage(now time.Time, cost float64) *schemas.SearchProviderConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	if b := p.config.Budget; b != nil && b.MaxLimit > 0 {
		if b.LastReset.IsZero() {
			b.LastReset = now
		}
		if cost > 0 {
			b.CurrentUsage += cost
		}
	}
	if rl := p.config.RateLimit; rl != nil && rl.RequestMaxLimit > 0 {
		if rl.RequestLastReset.IsZero() {
			rl.RequestLastReset = now
		}
		rl.RequestCurrentUsage++
	}
	return p.config.Clone()
}

func (p *providerRuntime) selectKey(pinnedKeyID string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.config.Keys) == 0 {
		return "", fmt.Errorf("search provider %q has no API keys", p.config.Name)
	}
	if pinnedKeyID != "" {
		for _, k := range p.config.Keys {
			if (k.ID == pinnedKeyID || k.Name == pinnedKeyID) && k.EnabledValue() {
				val := k.Value.GetValue()
				if strings.TrimSpace(val) == "" {
					return "", fmt.Errorf("pinned key %q on %q has an empty value", pinnedKeyID, p.config.Name)
				}
				return val, nil
			}
		}
		return "", fmt.Errorf("pinned key %q not found on search provider %q", pinnedKeyID, p.config.Name)
	}
	var eligible []schemas.SearchKey
	totalWeight := 0.0
	for _, k := range p.config.Keys {
		if !k.EnabledValue() || strings.TrimSpace(k.Value.GetValue()) == "" {
			continue
		}
		w := k.Weight
		if w <= 0 {
			w = 1
		}
		totalWeight += w
		eligible = append(eligible, k)
	}
	if len(eligible) == 0 {
		return "", fmt.Errorf("search provider %q has no enabled API keys with non-empty values", p.config.Name)
	}
	r := rand.Float64() * totalWeight
	acc := 0.0
	for _, k := range eligible {
		w := k.Weight
		if w <= 0 {
			w = 1
		}
		acc += w
		if r <= acc {
			return k.Value.GetValue(), nil
		}
	}
	return eligible[0].Value.GetValue(), nil
}

func (p *providerRuntime) snapshot() *schemas.SearchProviderConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.config.Clone()
}

// Manager coordinates search providers, routing rules, budget/rate-limit enforcement, and execution.
type Manager struct {
	providers  atomic.Pointer[map[string]*providerRuntime]
	rules      atomic.Pointer[[]schemas.SearchRoutingRule]
	writeMu    sync.Mutex
	store      Store
	invoker    LLMInvoker
	httpClient *http.Client
	logger     schemas.Logger
}

// NewManager creates a new search Manager.
func NewManager(store Store, invoker LLMInvoker, logger schemas.Logger) *Manager {
	m := &Manager{
		store:   store,
		invoker: invoker,
		logger:  logger,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
	emptyProviders := map[string]*providerRuntime{}
	emptyRules := []schemas.SearchRoutingRule{}
	m.providers.Store(&emptyProviders)
	m.rules.Store(&emptyRules)
	return m
}

// SetHTTPClient overrides the HTTP client used for external search service requests (useful in tests).
func (m *Manager) SetHTTPClient(client *http.Client) {
	if client != nil {
		m.httpClient = client
	}
}

// SetLLMInvoker sets or updates the LLMInvoker used for LLM-backed search providers.
func (m *Manager) SetLLMInvoker(invoker LLMInvoker) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.invoker = invoker
}

// Reload loads all search providers and routing rules from the store.
func (m *Manager) Reload(ctx context.Context) error {
	if m.store == nil {
		return nil
	}
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	provList, err := m.store.ListSearchProviders(ctx)
	if err != nil {
		return err
	}
	nextProvs := make(map[string]*providerRuntime, len(provList))
	for _, cfg := range provList {
		if cfg == nil {
			continue
		}
		nextProvs[cfg.Name] = &providerRuntime{config: cfg.Clone()}
	}
	m.providers.Store(&nextProvs)

	ruleList, err := m.store.ListSearchRoutingRules(ctx)
	if err != nil {
		return err
	}
	sortedRules := sortRules(ruleList)
	m.rules.Store(&sortedRules)
	return nil
}

func sortRules(rules []schemas.SearchRoutingRule) []schemas.SearchRoutingRule {
	out := make([]schemas.SearchRoutingRule, len(rules))
	copy(out, rules)
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := scopeRank(out[i].Scope), scopeRank(out[j].Scope)
		if ri != rj {
			return ri < rj
		}
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// HasEnabledProviders reports whether at least one enabled search provider is configured.
func (m *Manager) HasEnabledProviders() bool {
	provs := *m.providers.Load()
	for _, rt := range provs {
		if rt.snapshot().EnabledValue() {
			return true
		}
	}
	return false
}

// ListProviders returns a snapshot of all configured search providers, sorted by name.
func (m *Manager) ListProviders() []*schemas.SearchProviderConfig {
	provs := *m.providers.Load()
	out := make([]*schemas.SearchProviderConfig, 0, len(provs))
	for _, rt := range provs {
		out = append(out, rt.snapshot())
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// GetProvider returns a snapshot of one search provider by name.
func (m *Manager) GetProvider(name string) (*schemas.SearchProviderConfig, bool) {
	provs := *m.providers.Load()
	rt, ok := provs[name]
	if !ok {
		return nil, false
	}
	return rt.snapshot(), true
}

// UpsertProvider validates, persists (if store is present), and activates a search provider.
func (m *Manager) UpsertProvider(ctx context.Context, cfg *schemas.SearchProviderConfig, isCreate bool) (*schemas.SearchProviderConfig, error) {
	if cfg == nil {
		return nil, fmt.Errorf("%w: config is nil", ErrInvalidConfig)
	}
	cp := cfg.Clone()
	for i := range cp.Keys {
		if strings.TrimSpace(cp.Keys[i].ID) == "" {
			cp.Keys[i].ID = uuid.New().String()
		}
	}
	if err := cp.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}

	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	now := time.Now().UTC()
	oldMap := *m.providers.Load()
	existingRT, exists := oldMap[cp.Name]
	if isCreate && exists {
		return nil, fmt.Errorf("%w: search provider %q already exists", ErrInvalidConfig, cp.Name)
	}
	if !isCreate && !exists {
		return nil, ErrProviderMissing
	}
	if exists {
		prev := existingRT.snapshot()
		cp.CreatedAt = prev.CreatedAt
		// Preserve existingsecret values when redacted placeholders are sent back on update.
		if cp.Type == schemas.SearchProviderTypeService {
			prevByID := make(map[string]schemas.SearchKey, len(prev.Keys))
			for _, pk := range prev.Keys {
				prevByID[pk.ID] = pk
			}
			for i := range cp.Keys {
				if prevKey, ok := prevByID[cp.Keys[i].ID]; ok {
					if cp.Keys[i].Value.IsRedacted() || strings.TrimSpace(cp.Keys[i].Value.Val) == "" {
						cp.Keys[i].Value = *prevKey.Value.Clone()
					}
				}
			}
		}
		if cp.Budget != nil && prev.Budget != nil {
			if cp.Budget.CurrentUsage == 0 && prev.Budget.CurrentUsage > 0 {
				cp.Budget.CurrentUsage = prev.Budget.CurrentUsage
			}
			if cp.Budget.LastReset.IsZero() {
				cp.Budget.LastReset = prev.Budget.LastReset
			}
		}
		if cp.RateLimit != nil && prev.RateLimit != nil {
			if cp.RateLimit.RequestCurrentUsage == 0 && prev.RateLimit.RequestCurrentUsage > 0 {
				cp.RateLimit.RequestCurrentUsage = prev.RateLimit.RequestCurrentUsage
			}
			if cp.RateLimit.RequestLastReset.IsZero() {
				cp.RateLimit.RequestLastReset = prev.RateLimit.RequestLastReset
			}
		}
	} else {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now

	if m.store != nil {
		var err error
		if isCreate {
			err = m.store.CreateSearchProvider(ctx, cp)
		} else {
			err = m.store.UpdateSearchProvider(ctx, cp)
		}
		if err != nil {
			return nil, err
		}
	}

	nextMap := make(map[string]*providerRuntime, len(oldMap)+1)
	for k, v := range oldMap {
		nextMap[k] = v
	}
	nextMap[cp.Name] = &providerRuntime{config: cp.Clone()}
	m.providers.Store(&nextMap)
	return cp.Clone(), nil
}

// ResetProviderUsage zeroes the current budget and rate-limit counters for a search provider.
func (m *Manager) ResetProviderUsage(ctx context.Context, name string) (*schemas.SearchProviderConfig, error) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	oldMap := *m.providers.Load()
	rt, ok := oldMap[name]
	if !ok {
		return nil, ErrProviderMissing
	}
	now := time.Now().UTC()
	rt.mu.Lock()
	if rt.config.Budget != nil {
		rt.config.Budget.CurrentUsage = 0
		rt.config.Budget.LastReset = now
	}
	if rt.config.RateLimit != nil {
		rt.config.RateLimit.RequestCurrentUsage = 0
		rt.config.RateLimit.RequestLastReset = now
	}
	rt.config.UpdatedAt = now
	updated := rt.config.Clone()
	rt.mu.Unlock()

	if m.store != nil {
		if err := m.store.UpdateSearchProvider(ctx, updated); err != nil {
			return nil, err
		}
	}
	return updated, nil
}

// DeleteProvider removes a search provider by name.
func (m *Manager) DeleteProvider(ctx context.Context, name string) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	oldMap := *m.providers.Load()
	if _, ok := oldMap[name]; !ok {
		return ErrProviderMissing
	}
	if m.store != nil {
		if err := m.store.DeleteSearchProvider(ctx, name); err != nil {
			return err
		}
	}
	nextMap := make(map[string]*providerRuntime, len(oldMap))
	for k, v := range oldMap {
		if k != name {
			nextMap[k] = v
		}
	}
	m.providers.Store(&nextMap)
	return nil
}

// ListRoutingRules returns all configured search routing rules sorted by scope and priority.
func (m *Manager) ListRoutingRules() []schemas.SearchRoutingRule {
	rules := *m.rules.Load()
	out := make([]schemas.SearchRoutingRule, len(rules))
	copy(out, rules)
	return out
}

// GetRoutingRule returns a single search routing rule by ID.
func (m *Manager) GetRoutingRule(id string) (*schemas.SearchRoutingRule, bool) {
	for _, r := range *m.rules.Load() {
		if r.ID == id {
			cp := r
			return &cp, true
		}
	}
	return nil, false
}

// UpsertRoutingRule validates, persists, and updates a search routing rule in memory.
func (m *Manager) UpsertRoutingRule(ctx context.Context, rule *schemas.SearchRoutingRule, isCreate bool) (*schemas.SearchRoutingRule, error) {
	if rule == nil {
		return nil, fmt.Errorf("%w: rule is nil", ErrInvalidConfig)
	}
	cp := *rule
	cp.Name = strings.TrimSpace(cp.Name)
	if cp.Name == "" {
		return nil, fmt.Errorf("%w: rule name is required", ErrInvalidConfig)
	}
	if len(cp.Targets) == 0 {
		return nil, fmt.Errorf("%w: at least one target is required", ErrInvalidConfig)
	}
	for i := range cp.Targets {
		cp.Targets[i].Provider = strings.TrimSpace(cp.Targets[i].Provider)
		if cp.Targets[i].Provider == "" {
			return nil, fmt.Errorf("%w: target %d provider is required", ErrInvalidConfig, i+1)
		}
		if cp.Targets[i].Weight <= 0 {
			cp.Targets[i].Weight = 1
		}
		if cp.Targets[i].Priority <= 0 {
			cp.Targets[i].Priority = i + 1
		}
	}
	if cp.Strategy == "" {
		cp.Strategy = "priority"
	}
	if cp.Scope == "" {
		cp.Scope = "global"
	}

	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	now := time.Now().UTC()
	current := *m.rules.Load()
	foundIdx := -1
	for i := range current {
		if current[i].ID == cp.ID {
			foundIdx = i
			break
		}
	}
	if isCreate {
		if strings.TrimSpace(cp.ID) == "" {
			cp.ID = uuid.New().String()
		} else if foundIdx != -1 {
			return nil, fmt.Errorf("%w: rule %q already exists", ErrInvalidConfig, cp.ID)
		}
		cp.CreatedAt = now
	} else {
		if foundIdx == -1 {
			return nil, ErrRuleMissing
		}
		cp.CreatedAt = current[foundIdx].CreatedAt
	}
	cp.UpdatedAt = now

	if m.store != nil {
		var err error
		if isCreate {
			err = m.store.CreateSearchRoutingRule(ctx, &cp)
		} else {
			err = m.store.UpdateSearchRoutingRule(ctx, &cp)
		}
		if err != nil {
			return nil, err
		}
	}

	var next []schemas.SearchRoutingRule
	if isCreate {
		next = append(append([]schemas.SearchRoutingRule(nil), current...), cp)
	} else {
		next = make([]schemas.SearchRoutingRule, len(current))
		copy(next, current)
		next[foundIdx] = cp
	}
	sorted := sortRules(next)
	m.rules.Store(&sorted)
	return &cp, nil
}

// DeleteRoutingRule removes a search routing rule by ID.
func (m *Manager) DeleteRoutingRule(ctx context.Context, id string) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	current := *m.rules.Load()
	found := false
	next := make([]schemas.SearchRoutingRule, 0, len(current))
	for _, r := range current {
		if r.ID == id {
			found = true
			continue
		}
		next = append(next, r)
	}
	if !found {
		return ErrRuleMissing
	}
	if m.store != nil {
		if err := m.store.DeleteSearchRoutingRule(ctx, id); err != nil {
			return err
		}
	}
	m.rules.Store(&next)
	return nil
}

func (m *Manager) resolveCandidates(ctx *schemas.BifrostContext, req *schemas.BifrostSearchRequest) []searchCandidate {
	provs := *m.providers.Load()
	rules := *m.rules.Load()
	ec := extractEvalContext(ctx, req)

	// 1. Evaluate active Search Routing Rules in scope + priority order.
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if !ruleMatchesScope(rule, ec) {
			continue
		}
		if !evaluateSearchCEL(rule.CelExpression, ec) {
			continue
		}
		orderedTargets := orderRuleTargets(rule)
		candidates := make([]searchCandidate, 0, len(orderedTargets)+len(rule.Fallbacks))
		for _, t := range orderedTargets {
			candidates = append(candidates, searchCandidate{
				provider:      t.Provider,
				model:         t.Model,
				keyID:         t.KeyID,
				matchedRuleID: rule.ID,
				matchedRule:   rule.Name,
			})
		}
		for _, fb := range rule.Fallbacks {
			if strings.TrimSpace(fb.Provider) == "" {
				continue
			}
			candidates = append(candidates, searchCandidate{
				provider:      fb.Provider,
				model:         fb.Model,
				keyID:         fb.KeyID,
				matchedRuleID: rule.ID,
				matchedRule:   rule.Name,
			})
		}
		if len(candidates) > 0 {
			return candidates
		}
	}

	// 2. If caller requested a specific search provider and no routing rule overrode it, try that provider first.
	if req.Provider != "" {
		if _, ok := provs[req.Provider]; ok {
			return []searchCandidate{{
				provider: req.Provider,
				model:    req.Model,
			}}
		}
	}

	// 3. Default fallback chain: all enabled search providers in creation order.
	list := m.ListProviders()
	candidates := make([]searchCandidate, 0, len(list))
	for _, p := range list {
		if !p.EnabledValue() {
			continue
		}
		model := req.Model
		if p.Type == schemas.SearchProviderTypeLLM && model == "" && len(p.Models) > 0 {
			model = p.Models[0]
		}
		candidates = append(candidates, searchCandidate{
			provider: p.Name,
			model:    model,
		})
	}
	return candidates
}

// Search executes a unified web search request across the configured routing rules, budgets, rate limits, and fallbacks.
func (m *Manager) Search(ctx *schemas.BifrostContext, req *schemas.BifrostSearchRequest) (*schemas.BifrostSearchResponse, *schemas.BifrostError) {
	if req == nil || strings.TrimSpace(req.Query) == "" {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(400),
			Error:          &schemas.ErrorField{Message: "search query is required"},
		}
	}
	provs := *m.providers.Load()
	if len(provs) == 0 {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(503),
			Error:          &schemas.ErrorField{Message: "no search providers are configured in Bifrost"},
		}
	}

	candidates := m.resolveCandidates(ctx, req)
	if len(candidates) == 0 {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(503),
			Error:          &schemas.ErrorField{Message: "no enabled search providers matched the request"},
		}
	}

	var attemptErrors []string
	now := time.Now().UTC()

	for idx, cand := range candidates {
		if ctx != nil && ctx.Err() != nil {
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %v", cand.provider, ctx.Err()))
			break
		}
		rt, ok := provs[cand.provider]
		if !ok {
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: provider not found", cand.provider))
			continue
		}
		allowed, reason := rt.allowAndRollWindows(now)
		if !allowed {
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %s", cand.provider, reason))
			continue
		}

		cfg := rt.snapshot()
		var costPerSearch *float64
		if cfg.Budget != nil {
			costPerSearch = cfg.Budget.CostPerSearch
		}

		start := time.Now()
		var (
			resp *schemas.BifrostSearchResponse
			err  error
		)

		switch cfg.Type {
		case schemas.SearchProviderTypeService:
			var apiKey string
			apiKey, err = rt.selectKey(cand.keyID)
			if err != nil {
				attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %v", cand.provider, err))
				continue
			}
			switch cfg.ServiceType {
			case schemas.SearchServiceTavily:
				resp, err = executeTavilySearch(ctx, m.httpClient, cfg.BaseURL, apiKey, costPerSearch, req)
			case schemas.SearchServiceExa:
				resp, err = executeExaSearch(ctx, m.httpClient, cfg.BaseURL, apiKey, costPerSearch, req)
			case schemas.SearchServiceBrave:
				resp, err = executeBraveSearch(ctx, m.httpClient, cfg.BaseURL, apiKey, costPerSearch, req)
			default:
				err = fmt.Errorf("unsupported service_type %q", cfg.ServiceType)
			}
		case schemas.SearchProviderTypeLLM:
			model := strings.TrimSpace(cand.model)
			if model == "" {
				if req.Model != "" {
					model = req.Model
				} else if len(cfg.Models) > 0 {
					model = cfg.Models[0]
				}
			}
			if model == "" {
				attemptErrors = append(attemptErrors, fmt.Sprintf("%s: no model configured for LLM search", cand.provider))
				continue
			}
			m.writeMu.Lock()
			invoker := m.invoker
			m.writeMu.Unlock()
			resp, err = executeLLMSearch(ctx, invoker, cfg.LLMProvider, model, cand.keyID, costPerSearch, req)
		default:
			err = fmt.Errorf("unknown search provider type %q", cfg.Type)
		}

		if err != nil {
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %v", cand.provider, err))
			if m.logger != nil {
				m.logger.Warn("search attempt %d (%s) failed, trying next fallback if available: %v", idx+1, cand.provider, err)
			}
			continue
		}

		resp.Provider = cfg.Name
		resp.MatchedRuleID = cand.matchedRuleID
		resp.MatchedRuleName = cand.matchedRule
		resp.FallbackIndex = idx
		resp.LatencyMs = time.Since(start).Milliseconds()

		updated := rt.recordUsage(now, resp.Usage.Cost)
		if m.store != nil && (updated.Budget != nil || updated.RateLimit != nil) {
			_ = m.store.UpdateSearchProvider(ctx, updated)
		}
		return resp, nil
	}

	return nil, &schemas.BifrostError{
		IsBifrostError: true,
		StatusCode:     new(502),
		Error: &schemas.ErrorField{
			Message: fmt.Sprintf("all search providers failed: %s", strings.Join(attemptErrors, "; ")),
		},
	}
}

// GatewaySearchTool returns the ChatTool declaration for Bifrost's built-in web_search function tool.
func GatewaySearchTool() schemas.ChatTool {
	desc := "Search the web for current information, news, documentation, and facts."
	return schemas.ChatTool{
		Type: schemas.ChatToolTypeFunction,
		Function: &schemas.ChatToolFunction{
			Name:        schemas.InjectedToolNameWebSearch,
			Description: &desc,
			Parameters: &schemas.ToolFunctionParameters{
				Type: "object",
				Properties: schemas.NewOrderedMapFromPairs(
					schemas.KV("query", map[string]any{
						"type":        "string",
						"description": "The search query to look up on the web",
					}),
					schemas.KV("max_results", map[string]any{
						"type":        "integer",
						"description": "Maximum number of results to return (default 5)",
					}),
					schemas.KV("topic", map[string]any{
						"type":        "string",
						"enum":        []string{"general", "news"},
						"description": "Search topic category",
					}),
				),
				Required: []string{"query"},
			},
		},
	}
}

// ExecuteToolCall executes a ChatAssistantMessageToolCall for web_search and formats the result as a tool ChatMessage.
func (m *Manager) ExecuteToolCall(ctx *schemas.BifrostContext, call schemas.ChatAssistantMessageToolCall) *schemas.ChatMessage {
	var args struct {
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
		Topic      string `json:"topic"`
	}
	if call.Function.Arguments != "" {
		_ = sonic.Unmarshal([]byte(call.Function.Arguments), &args)
	}
	if strings.TrimSpace(args.Query) == "" {
		msg := "web_search error: query argument is required"
		return &schemas.ChatMessage{
			Role:            schemas.ChatMessageRoleTool,
			Content:         &schemas.ChatMessageContent{ContentStr: &msg},
			ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: call.ID, IsError: new(true)},
		}
	}

	resp, bifrostErr := m.Search(ctx, &schemas.BifrostSearchRequest{
		Query:      args.Query,
		MaxResults: args.MaxResults,
		Topic:      args.Topic,
	})
	if bifrostErr != nil {
		msg := bifrostErr.GetErrorString()
		return &schemas.ChatMessage{
			Role:            schemas.ChatMessageRoleTool,
			Content:         &schemas.ChatMessageContent{ContentStr: &msg},
			ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: call.ID, IsError: new(true)},
		}
	}

	var formatted strings.Builder
	if resp.Answer != "" {
		formatted.WriteString("Summary:\n")
		formatted.WriteString(resp.Answer)
		formatted.WriteString("\n\n")
	}
	if len(resp.Results) > 0 {
		formatted.WriteString("Search Results:\n")
		for i, item := range resp.Results {
			fmt.Fprintf(&formatted, "[%d] %s\nURL: %s\n", i+1, item.Title, item.URL)
			if item.Content != "" {
				fmt.Fprintf(&formatted, "Snippet: %s\n", item.Content)
			}
			formatted.WriteString("\n")
		}
	}
	if formatted.Len() == 0 {
		formatted.WriteString("No results found.")
	}
	out := formatted.String()
	return &schemas.ChatMessage{
		Role:            schemas.ChatMessageRoleTool,
		Content:         &schemas.ChatMessageContent{ContentStr: &out},
		ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: call.ID},
	}
}
