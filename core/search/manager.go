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

// UsageStatusProvider resolves live governance budget_used and tokens_used percentages
// for Search Routing Rule CEL evaluation when a governance plugin is active.
type UsageStatusProvider func(ctx *schemas.BifrostContext, provider schemas.ModelProvider, model string) (budgetUsed float64, tokensUsed float64)

var (
	ErrStoreDisabled   = errors.New("config store is disabled: search configuration cannot be persisted")
	ErrInvalidConfig   = errors.New("invalid search configuration")
	ErrProviderMissing = errors.New("search provider not found")
	ErrRuleMissing     = errors.New("search routing rule not found")
	ErrNoRuleMatched   = errors.New("no search routing rule matched and no target provider was specified")
)

type providerRuntime struct {
	mu         sync.Mutex
	config     *schemas.SearchProviderConfig
	httpClient *http.Client
}

func newProviderRuntime(cfg *schemas.SearchProviderConfig, customClient *http.Client) *providerRuntime {
	timeout := time.Duration(cfg.EffectiveTimeoutSeconds()) * time.Second
	client := customClient
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	return &providerRuntime{
		config:     cfg.Clone(),
		httpClient: client,
	}
}

func (p *providerRuntime) client(override *http.Client) *http.Client {
	if override != nil {
		return override
	}
	p.mu.Lock()
	c := p.httpClient
	p.mu.Unlock()
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 30 * time.Second}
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

type selectedKey struct {
	id    string
	name  string
	value string
}

// orderedKeys returns eligible enabled keys ordered for failover:
// when pinnedKeyID is non-empty, only that key is returned;
// otherwise keys with explicit Priority (>0) come first ordered ascending (with weighted random within equal priorities),
// followed by unprioritized keys (Priority == 0) ordered by weighted random.
func (p *providerRuntime) orderedKeys(pinnedKeyID string) ([]selectedKey, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.config.Keys) == 0 {
		return nil, fmt.Errorf("search provider %q has no API keys", p.config.Name)
	}
	if pinnedKeyID != "" {
		for _, k := range p.config.Keys {
			if (k.ID == pinnedKeyID || k.Name == pinnedKeyID) && k.EnabledValue() {
				val := strings.TrimSpace(k.Value.GetValue())
				if val == "" {
					return nil, fmt.Errorf("pinned key %q on %q has an empty value", pinnedKeyID, p.config.Name)
				}
				return []selectedKey{{id: k.ID, name: k.Name, value: val}}, nil
			}
		}
		return nil, fmt.Errorf("pinned key %q not found or disabled on search provider %q", pinnedKeyID, p.config.Name)
	}

	var prioritized []schemas.SearchKey
	var unprioritized []schemas.SearchKey
	for _, k := range p.config.Keys {
		if !k.EnabledValue() || strings.TrimSpace(k.Value.GetValue()) == "" {
			continue
		}
		if k.Priority > 0 {
			prioritized = append(prioritized, k)
		} else {
			unprioritized = append(unprioritized, k)
		}
	}
	if len(prioritized) == 0 && len(unprioritized) == 0 {
		return nil, fmt.Errorf("search provider %q has no enabled API keys with non-empty values", p.config.Name)
	}

	out := make([]selectedKey, 0, len(prioritized)+len(unprioritized))
	if len(prioritized) > 0 {
		sort.SliceStable(prioritized, func(i, j int) bool {
			return prioritized[i].Priority < prioritized[j].Priority
		})
		// Group equal priorities and pick weighted order within each priority tier.
		for i := 0; i < len(prioritized); {
			j := i + 1
			for j < len(prioritized) && prioritized[j].Priority == prioritized[i].Priority {
				j++
			}
			for _, k := range weightedOrderKeys(prioritized[i:j]) {
				out = append(out, selectedKey{id: k.ID, name: k.Name, value: k.Value.GetValue()})
			}
			i = j
		}
	}
	for _, k := range weightedOrderKeys(unprioritized) {
		out = append(out, selectedKey{id: k.ID, name: k.Name, value: k.Value.GetValue()})
	}
	return out, nil
}

func weightedOrderKeys(keys []schemas.SearchKey) []schemas.SearchKey {
	if len(keys) <= 1 {
		return keys
	}
	remaining := append([]schemas.SearchKey(nil), keys...)
	ordered := make([]schemas.SearchKey, 0, len(keys))
	for len(remaining) > 0 {
		totalWeight := 0.0
		for _, k := range remaining {
			w := k.Weight
			if w <= 0 {
				w = 1
			}
			totalWeight += w
		}
		r := rand.Float64() * totalWeight
		acc := 0.0
		chosen := 0
		for i, k := range remaining {
			w := k.Weight
			if w <= 0 {
				w = 1
			}
			acc += w
			if r <= acc {
				chosen = i
				break
			}
		}
		ordered = append(ordered, remaining[chosen])
		remaining = append(remaining[:chosen], remaining[chosen+1:]...)
	}
	return ordered
}

func (p *providerRuntime) snapshot() *schemas.SearchProviderConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.config.Clone()
}

// Manager coordinates search providers, routing rules, budget/rate-limit enforcement,
// multi-tool pending state, and execution.
type Manager struct {
	providers     atomic.Pointer[map[string]*providerRuntime]
	rules         atomic.Pointer[[]compiledSearchRule]
	writeMu       sync.Mutex
	store         Store
	invoker       LLMInvoker
	httpClient    *http.Client // optional test override; nil means per-provider timeout client
	usageProvider UsageStatusProvider
	pending       *PendingSearchManager
	logger        schemas.Logger
}

// NewManager creates a new search Manager.
func NewManager(store Store, invoker LLMInvoker, logger schemas.Logger) *Manager {
	m := &Manager{
		store:   store,
		invoker: invoker,
		pending: NewPendingSearchManager(),
		logger:  logger,
	}
	emptyProviders := map[string]*providerRuntime{}
	emptyRules := []compiledSearchRule{}
	m.providers.Store(&emptyProviders)
	m.rules.Store(&emptyRules)
	return m
}

// Pending returns the bounded multi-tool pending search result manager.
func (m *Manager) Pending() *PendingSearchManager {
	if m == nil {
		return nil
	}
	return m.pending
}

// StorePendingMultiTool stores completed web_search calls keyed by the client-visible non-search tool call IDs.
func (m *Manager) StorePendingMultiTool(nonSearchToolCallIDs []string, calls []PendingWebSearchCall) {
	if m == nil || m.pending == nil {
		return
	}
	m.pending.Store(nonSearchToolCallIDs, calls)
}

// ConsumePendingMultiTool retrieves and removes any pending web_search calls matching toolCallIDs.
func (m *Manager) ConsumePendingMultiTool(toolCallIDs []string) []PendingWebSearchCall {
	if m == nil || m.pending == nil {
		return nil
	}
	return m.pending.Consume(toolCallIDs)
}

// SetHTTPClient overrides the HTTP client used for external search service requests (useful in tests).
func (m *Manager) SetHTTPClient(client *http.Client) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.httpClient = client
}

// SetLLMInvoker sets or updates the LLMInvoker used for LLM-backed search providers.
func (m *Manager) SetLLMInvoker(invoker LLMInvoker) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.invoker = invoker
}

// SetUsageStatusProvider configures an optional callback for reading governance budget_used and tokens_used.
func (m *Manager) SetUsageStatusProvider(fn UsageStatusProvider) {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	m.usageProvider = fn
}

// Reload loads all search providers and routing rules from the store, compiling rule CEL expressions once.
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
		nextProvs[cfg.Name] = newProviderRuntime(cfg, m.httpClient)
	}
	m.providers.Store(&nextProvs)

	ruleList, err := m.store.ListSearchRoutingRules(ctx)
	if err != nil {
		return err
	}
	compiled, err := compileAndSortRules(ruleList)
	if err != nil {
		return err
	}
	m.rules.Store(&compiled)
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
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func compileAndSortRules(rules []schemas.SearchRoutingRule) ([]compiledSearchRule, error) {
	sorted := sortRules(rules)
	out := make([]compiledSearchRule, 0, len(sorted))
	for _, r := range sorted {
		cr, err := compileSearchRule(r)
		if err != nil {
			// On reload from DB, skip broken legacy rule compilation with fallback nil or fail?
			// Log/compile error: if a legacy rule fails compilation, keep compiled error non-fatal on load by treating as non-matching if needed, or return err.
			// Here rules are validated on save, so compile errors shouldn't occur in normal operation.
			return nil, fmt.Errorf("rule %q (%s): %w", r.Name, r.ID, err)
		}
		out = append(out, cr)
	}
	return out, nil
}

// HasEnabledProviders reports whether at least one enabled dedicated search provider is configured.
func (m *Manager) HasEnabledProviders() bool {
	if m == nil {
		return false
	}
	provs := *m.providers.Load()
	for _, rt := range provs {
		if rt.snapshot().EnabledValue() {
			return true
		}
	}
	return false
}

// HasEnabledRules reports whether at least one enabled Search Routing Rule is configured.
func (m *Manager) HasEnabledRules() bool {
	if m == nil {
		return false
	}
	rules := *m.rules.Load()
	for i := range rules {
		if rules[i].rule.Enabled {
			return true
		}
	}
	return false
}

// ListProviders returns a snapshot of all configured search providers, sorted by creation time then name.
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
		// Preserve existing secret values when redacted placeholders are sent back on update.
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
	nextMap[cp.Name] = newProviderRuntime(cp, m.httpClient)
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
	compiled := *m.rules.Load()
	out := make([]schemas.SearchRoutingRule, len(compiled))
	for i := range compiled {
		out[i] = compiled[i].rule
	}
	return out
}

// GetRoutingRule returns a single search routing rule by ID.
func (m *Manager) GetRoutingRule(id string) (*schemas.SearchRoutingRule, bool) {
	for _, cr := range *m.rules.Load() {
		if cr.rule.ID == id {
			cp := cr.rule
			return &cp, true
		}
	}
	return nil, false
}

// UpsertRoutingRule validates (including cel-go compilation), persists, and updates a search routing rule in memory.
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
		cp.Targets[i].TargetType = cp.Targets[i].EffectiveTargetType()
		cp.Targets[i].Provider = strings.TrimSpace(cp.Targets[i].Provider)
		cp.Targets[i].Model = strings.TrimSpace(cp.Targets[i].Model)
		cp.Targets[i].KeyID = strings.TrimSpace(cp.Targets[i].KeyID)
		if cp.Targets[i].Provider == "" {
			return nil, fmt.Errorf("%w: target %d provider is required", ErrInvalidConfig, i+1)
		}
		if cp.Targets[i].TargetType == schemas.SearchTargetTypeLLM && cp.Targets[i].Model == "" {
			return nil, fmt.Errorf("%w: target %d model is required for LLM target", ErrInvalidConfig, i+1)
		}
		if cp.Targets[i].Weight <= 0 {
			cp.Targets[i].Weight = 1
		}
		if cp.Targets[i].Priority <= 0 {
			cp.Targets[i].Priority = i + 1
		}
	}
	for i := range cp.Fallbacks {
		cp.Fallbacks[i].TargetType = cp.Fallbacks[i].EffectiveTargetType()
		cp.Fallbacks[i].Provider = strings.TrimSpace(cp.Fallbacks[i].Provider)
		cp.Fallbacks[i].Model = strings.TrimSpace(cp.Fallbacks[i].Model)
		cp.Fallbacks[i].KeyID = strings.TrimSpace(cp.Fallbacks[i].KeyID)
	}
	if cp.Strategy == "" {
		cp.Strategy = "priority"
	}
	if cp.Scope == "" {
		cp.Scope = "global"
	}

	compiledRule, err := compileSearchRule(cp)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}

	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	now := time.Now().UTC()
	current := *m.rules.Load()
	foundIdx := -1
	for i := range current {
		if current[i].rule.ID == cp.ID {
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
		cp.CreatedAt = current[foundIdx].rule.CreatedAt
	}
	cp.UpdatedAt = now
	compiledRule.rule = cp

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

	rawRules := make([]schemas.SearchRoutingRule, 0, len(current)+1)
	compiledByID := make(map[string]compiledSearchRule, len(current)+1)
	for i := range current {
		if !isCreate && i == foundIdx {
			continue
		}
		rawRules = append(rawRules, current[i].rule)
		compiledByID[current[i].rule.ID] = current[i]
	}
	rawRules = append(rawRules, cp)
	compiledByID[cp.ID] = compiledRule

	sorted := sortRules(rawRules)
	nextCompiled := make([]compiledSearchRule, 0, len(sorted))
	for _, r := range sorted {
		nextCompiled = append(nextCompiled, compiledByID[r.ID])
	}
	m.rules.Store(&nextCompiled)
	return &cp, nil
}

// DeleteRoutingRule removes a search routing rule by ID.
func (m *Manager) DeleteRoutingRule(ctx context.Context, id string) error {
	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	current := *m.rules.Load()
	found := false
	next := make([]compiledSearchRule, 0, len(current))
	for _, cr := range current {
		if cr.rule.ID == id {
			found = true
			continue
		}
		next = append(next, cr)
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

// MatchRule evaluates Search Routing Rules for an incoming BifrostRequest.
// Returns nil immediately when no enabled rules exist or none match.
func (m *Manager) MatchRule(ctx *schemas.BifrostContext, req *schemas.BifrostRequest, input *SearchEvalInput) *schemas.SearchRoutingRule {
	if m == nil || !m.HasEnabledRules() {
		return nil
	}
	searchReq := ExtractSearchRequestFromBifrostRequest(req)
	evalInput := input
	if evalInput == nil {
		evalInput = m.buildEvalInputFromBifrostRequest(ctx, req, searchReq)
	}
	return m.MatchSearchRule(ctx, searchReq, evalInput)
}

func (m *Manager) buildEvalInputFromBifrostRequest(ctx *schemas.BifrostContext, req *schemas.BifrostRequest, searchReq *schemas.BifrostSearchRequest) *SearchEvalInput {
	in := &SearchEvalInput{
		RequestType:   "search",
		RequestMethod: "POST",
	}
	if req != nil {
		switch req.RequestType {
		case schemas.ChatCompletionRequest:
			in.RequestType = "chat"
		case schemas.ChatCompletionStreamRequest:
			in.RequestType = "chat"
			in.Stream = true
		case schemas.ResponsesRequest:
			in.RequestType = "responses"
		case schemas.ResponsesStreamRequest:
			in.RequestType = "responses"
			in.Stream = true
		}
		in.HasOtherTools = DetectWebSearchIntent(req) == WebSearchIntentMultiTool
		if req.ChatRequest != nil && req.ChatRequest.Params != nil && req.ChatRequest.Params.Reasoning != nil && req.ChatRequest.Params.Reasoning.Effort != nil {
			in.ReasoningEffort = *req.ChatRequest.Params.Reasoning.Effort
		} else if req.ResponsesRequest != nil && req.ResponsesRequest.Params != nil && req.ResponsesRequest.Params.Reasoning != nil && req.ResponsesRequest.Params.Reasoning.Effort != nil {
			in.ReasoningEffort = *req.ResponsesRequest.Params.Reasoning.Effort
		}
	}
	m.populateUsageMetrics(ctx, searchReq, in)
	return in
}

func (m *Manager) populateUsageMetrics(ctx *schemas.BifrostContext, searchReq *schemas.BifrostSearchRequest, in *SearchEvalInput) {
	if m == nil || in == nil {
		return
	}
	m.writeMu.Lock()
	usageFn := m.usageProvider
	m.writeMu.Unlock()
	if usageFn != nil && searchReq != nil {
		prov, mod := NormalizeProviderModel(searchReq.Provider, searchReq.Model)
		in.BudgetUsed, in.TokensUsed = usageFn(ctx, schemas.ModelProvider(prov), mod)
	}
}

// MatchSearchRule evaluates Search Routing Rules against a BifrostSearchRequest and SearchEvalInput.
// Returns the first matching enabled rule, or nil if no rule matches.
func (m *Manager) MatchSearchRule(ctx *schemas.BifrostContext, req *schemas.BifrostSearchRequest, input *SearchEvalInput) *schemas.SearchRoutingRule {
	if m == nil {
		return nil
	}
	rules := *m.rules.Load()
	hasEnabled := false
	for i := range rules {
		if rules[i].rule.Enabled {
			hasEnabled = true
			break
		}
	}
	if !hasEnabled {
		return nil
	}

	if input == nil {
		input = &SearchEvalInput{RequestType: "search", RequestMethod: "POST"}
		m.populateUsageMetrics(ctx, req, input)
	} else if input.BudgetUsed == 0 && input.TokensUsed == 0 {
		m.populateUsageMetrics(ctx, req, input)
	}

	ec := BuildSearchEvalContext(ctx, req, input)
	var vars map[string]any

	for i := range rules {
		cr := &rules[i]
		if !cr.rule.Enabled {
			continue
		}
		if !ruleMatchesScope(cr.rule, ec) {
			continue
		}
		if cr.program != nil {
			if vars == nil {
				vars = ec.ToCELVars()
			}
			matched, err := evalCompiledCEL(cr.program, vars)
			if err != nil {
				if m.logger != nil {
					m.logger.Warn("search routing rule %q CEL eval error: %v", cr.rule.Name, err)
				}
				continue
			}
			if !matched {
				continue
			}
		}
		cp := cr.rule
		return &cp
	}
	return nil
}

func candidatesFromRule(rule schemas.SearchRoutingRule) []searchCandidate {
	orderedTargets := orderRuleTargets(rule)
	candidates := make([]searchCandidate, 0, len(orderedTargets)+len(rule.Fallbacks))
	for _, t := range orderedTargets {
		candidates = append(candidates, searchCandidate{
			targetType:    t.EffectiveTargetType(),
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
			targetType:    fb.EffectiveTargetType(),
			provider:      fb.Provider,
			model:         fb.Model,
			keyID:         fb.KeyID,
			matchedRuleID: rule.ID,
			matchedRule:   rule.Name,
		})
	}
	return candidates
}

// resolveCandidates resolves target candidates for POST /v1/search:
// 1. First matching enabled Search Routing Rule.
// 2. If NO rule matched, explicit target from payload (provider, model matching a dedicated search provider, or provider/model).
// Never falls back to an unconfigured "all enabled search providers" chain.
func (m *Manager) resolveCandidates(ctx *schemas.BifrostContext, req *schemas.BifrostSearchRequest) []searchCandidate {
	if rule := m.MatchSearchRule(ctx, req, nil); rule != nil {
		if cands := candidatesFromRule(*rule); len(cands) > 0 {
			return cands
		}
	}

	provs := *m.providers.Load()
	normProv, normModel := NormalizeProviderModel(req.Provider, req.Model)

	if normProv != "" {
		// Dedicated search provider explicitly named in provider (or provider/model).
		if _, ok := provs[normProv]; ok {
			return []searchCandidate{{
				targetType: schemas.SearchTargetTypeService,
				provider:   normProv,
				model:      normModel,
			}}
		}
		// Explicit LLM model provider (e.g. provider: "gemini", model: "gemini-2.5-flash" or model: "antigravity/gemini-3.5-flash-lite").
		if normModel != "" {
			return []searchCandidate{{
				targetType: schemas.SearchTargetTypeLLM,
				provider:   normProv,
				model:      normModel,
			}}
		}
	}

	// If provider was omitted and model matches a configured dedicated search provider name (e.g. model: "exa").
	if normProv == "" && normModel != "" {
		if _, ok := provs[normModel]; ok {
			return []searchCandidate{{
				targetType: schemas.SearchTargetTypeService,
				provider:   normModel,
			}}
		}
	}

	return nil
}

// Search executes a unified web search request via rule matching or explicit POST /v1/search target.
func (m *Manager) Search(ctx *schemas.BifrostContext, req *schemas.BifrostSearchRequest) (*schemas.BifrostSearchResponse, *schemas.BifrostError) {
	if req == nil || strings.TrimSpace(req.Query) == "" {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(400),
			Error:          &schemas.ErrorField{Message: "search query is required"},
		}
	}

	candidates := m.resolveCandidates(ctx, req)
	if len(candidates) == 0 {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(404),
			Error:          &schemas.ErrorField{Message: ErrNoRuleMatched.Error()},
		}
	}

	return m.executeCandidates(ctx, req, candidates)
}

// ExecuteSearchWithRule executes req strictly against the given matched rule's targets and fallbacks.
func (m *Manager) ExecuteSearchWithRule(ctx *schemas.BifrostContext, rule *schemas.SearchRoutingRule, req *schemas.BifrostSearchRequest) (*schemas.BifrostSearchResponse, *schemas.BifrostError) {
	if rule == nil {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(404),
			Error:          &schemas.ErrorField{Message: ErrNoRuleMatched.Error()},
		}
	}
	if req == nil || strings.TrimSpace(req.Query) == "" {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(400),
			Error:          &schemas.ErrorField{Message: "search query is required"},
		}
	}
	candidates := candidatesFromRule(*rule)
	if len(candidates) == 0 {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     new(400),
			Error:          &schemas.ErrorField{Message: fmt.Sprintf("search routing rule %q has no targets", rule.Name)},
		}
	}
	return m.executeCandidates(ctx, req, candidates)
}

func isRetryableSearchKeyError(err error) bool {
	if err == nil {
		return false
	}
	var ue *upstreamError
	if errors.As(err, &ue) {
		switch ue.statusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests, http.StatusPaymentRequired:
			return true
		}
		if ue.statusCode >= 500 {
			return true
		}
		return false
	}
	// Network / timeout errors are retryable across keys unless context itself was cancelled.
	return !errors.Is(err, context.Canceled)
}

func (m *Manager) executeCandidates(ctx *schemas.BifrostContext, req *schemas.BifrostSearchRequest, candidates []searchCandidate) (*schemas.BifrostSearchResponse, *schemas.BifrostError) {
	if ctx == nil {
		ctx = schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	}
	provs := *m.providers.Load()
	var attemptErrors []string
	now := time.Now().UTC()

	for idx, cand := range candidates {
		if ctx != nil && ctx.Err() != nil {
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %v", cand.provider, ctx.Err()))
			break
		}

		// Determine whether candidate is a dedicated search service or an LLM Model Provider target.
		rt, inDedicatedStore := provs[cand.provider]
		isLLMTarget := cand.targetType == schemas.SearchTargetTypeLLM ||
			(cand.targetType == "" && inDedicatedStore && rt.snapshot().Type == schemas.SearchProviderTypeLLM) ||
			(cand.targetType == "" && !inDedicatedStore && cand.model != "")

		if isLLMTarget {
			llmProvider := schemas.ModelProvider(cand.provider)
			model := strings.TrimSpace(cand.model)
			var costPerSearch *float64

			// Support legacy type:"llm" rows in config_search_providers during transition.
			if inDedicatedStore {
				allowed, reason := rt.allowAndRollWindows(now)
				if !allowed {
					attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %s", cand.provider, reason))
					continue
				}
				cfg := rt.snapshot()
				if cfg.Type == schemas.SearchProviderTypeLLM {
					llmProvider = cfg.LLMProvider
					if model == "" && len(cfg.Models) > 0 {
						model = cfg.Models[0]
					}
					if cfg.Budget != nil {
						costPerSearch = cfg.Budget.CostPerSearch
					}
				}
			}

			if model == "" {
				model = strings.TrimSpace(req.Model)
			}
			if model == "" {
				attemptErrors = append(attemptErrors, fmt.Sprintf("%s: no model configured for LLM search", cand.provider))
				continue
			}

			m.writeMu.Lock()
			invoker := m.invoker
			m.writeMu.Unlock()

			start := time.Now()
			resp, err := executeLLMSearch(ctx, invoker, llmProvider, model, cand.keyID, costPerSearch, req)
			if err != nil {
				attemptErrors = append(attemptErrors, fmt.Sprintf("%s/%s: %v", llmProvider, model, err))
				if m.logger != nil {
					m.logger.Warn("search attempt %d (%s/%s) failed, trying next fallback if available: %v", idx+1, llmProvider, model, err)
				}
				continue
			}
			resp.Provider = cand.provider
			resp.MatchedRuleID = cand.matchedRuleID
			resp.MatchedRuleName = cand.matchedRule
			resp.FallbackIndex = idx
			resp.LatencyMs = time.Since(start).Milliseconds()

			if inDedicatedStore {
				updated := rt.recordUsage(now, resp.Usage.Cost)
				if m.store != nil && (updated.Budget != nil || updated.RateLimit != nil) {
					_ = m.store.UpdateSearchProvider(ctx, updated)
				}
			}
			return resp, nil
		}

		// Dedicated search service path.
		if !inDedicatedStore {
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: search provider not found", cand.provider))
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

		keys, err := rt.orderedKeys(cand.keyID)
		if err != nil {
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %v", cand.provider, err))
			continue
		}

		httpClient := rt.client(m.httpClient)
		start := time.Now()
		var (
			resp    *schemas.BifrostSearchResponse
			lastErr error
		)

		for keyIdx, key := range keys {
			if ctx != nil && ctx.Err() != nil {
				lastErr = ctx.Err()
				break
			}
			switch cfg.ServiceType {
			case schemas.SearchServiceTavily:
				resp, lastErr = executeTavilySearch(ctx, httpClient, cfg.BaseURL, key.value, costPerSearch, req)
			case schemas.SearchServiceExa:
				resp, lastErr = executeExaSearch(ctx, httpClient, cfg.BaseURL, key.value, costPerSearch, req)
			case schemas.SearchServiceBrave:
				resp, lastErr = executeBraveSearch(ctx, httpClient, cfg.BaseURL, key.value, costPerSearch, req)
			default:
				lastErr = fmt.Errorf("unsupported service_type %q", cfg.ServiceType)
			}
			if lastErr == nil {
				break
			}
			if keyIdx+1 < len(keys) && isRetryableSearchKeyError(lastErr) {
				if m.logger != nil {
					m.logger.Warn("search provider %s key %q failed (%v), failing over to next key", cfg.Name, key.name, lastErr)
				}
				continue
			}
			break
		}

		if lastErr != nil {
			attemptErrors = append(attemptErrors, fmt.Sprintf("%s: %v", cand.provider, lastErr))
			if m.logger != nil {
				m.logger.Warn("search attempt %d (%s) failed, trying next fallback if available: %v", idx+1, cand.provider, lastErr)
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
			Message: fmt.Sprintf("all search targets failed: %s", strings.Join(attemptErrors, "; ")),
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
	return m.ExecuteToolCallWithRule(ctx, nil, call)
}

// ExecuteToolCallWithRule executes a web_search tool call against the matched Search Routing Rule (when non-nil)
// or falls back to Search() evaluation.
func (m *Manager) ExecuteToolCallWithRule(ctx *schemas.BifrostContext, rule *schemas.SearchRoutingRule, call schemas.ChatAssistantMessageToolCall) *schemas.ChatMessage {
	searchReq := ParseSearchToolArguments(call.Function.Arguments)
	if strings.TrimSpace(searchReq.Query) == "" {
		msg := "web_search error: query argument is required"
		return &schemas.ChatMessage{
			Role:            schemas.ChatMessageRoleTool,
			Content:         &schemas.ChatMessageContent{ContentStr: &msg},
			ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: call.ID, IsError: new(true)},
		}
	}

	var (
		resp       *schemas.BifrostSearchResponse
		bifrostErr *schemas.BifrostError
	)
	if rule != nil {
		resp, bifrostErr = m.ExecuteSearchWithRule(ctx, rule, searchReq)
	} else {
		resp, bifrostErr = m.Search(ctx, searchReq)
	}
	if bifrostErr != nil {
		msg := bifrostErr.GetErrorString()
		return &schemas.ChatMessage{
			Role:            schemas.ChatMessageRoleTool,
			Content:         &schemas.ChatMessageContent{ContentStr: &msg},
			ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: call.ID, IsError: new(true)},
		}
	}

	out := FormatSearchResultText(resp)
	return &schemas.ChatMessage{
		Role:            schemas.ChatMessageRoleTool,
		Content:         &schemas.ChatMessageContent{ContentStr: &out},
		ChatToolMessage: &schemas.ChatToolMessage{ToolCallID: call.ID},
	}
}

// FormatSearchResultText formats a BifrostSearchResponse into human- and LLM-readable markdown text.
func FormatSearchResultText(resp *schemas.BifrostSearchResponse) string {
	if resp == nil {
		return "No results found."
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
	return formatted.String()
}
