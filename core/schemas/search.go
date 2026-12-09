package schemas

import (
	"fmt"
	"strings"
	"time"
)

// SearchProviderType distinguishes LLM-backed search from external search API services.
type SearchProviderType string

const (
	SearchProviderTypeLLM     SearchProviderType = "llm"     // Uses an existing Bifrost LLM provider and its keys
	SearchProviderTypeService SearchProviderType = "service" // Uses an external search API (Tavily, Exa, Brave)
)

// SearchServiceType identifies the built-in external search API service.
type SearchServiceType string

const (
	SearchServiceTavily SearchServiceType = "tavily"
	SearchServiceExa    SearchServiceType = "exa"
	SearchServiceBrave  SearchServiceType = "brave"
)

const (
	SearchTargetTypeService = "service"
	SearchTargetTypeLLM     = "llm"
)

// SearchKey represents one API key configured on a service-type SearchProviderConfig.
type SearchKey struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Value    SecretVar `json:"value"`
	Weight   float64   `json:"weight"`
	Priority int       `json:"priority,omitempty"`
	Enabled  *bool     `json:"enabled,omitempty"`
}

// EnabledValue returns true unless Enabled is explicitly false.
func (k SearchKey) EnabledValue() bool {
	return k.Enabled == nil || *k.Enabled
}

// Clone returns a deep copy of SearchKey.
func (k SearchKey) Clone() SearchKey {
	cp := k
	if v := k.Value.Clone(); v != nil {
		cp.Value = *v
	}
	if k.Enabled != nil {
		b := *k.Enabled
		cp.Enabled = &b
	}
	return cp
}

// Redacted returns a copy of SearchKey with the secret value masked.
func (k SearchKey) Redacted() SearchKey {
	cp := k.Clone()
	if r := cp.Value.Redacted(); r != nil {
		cp.Value = *r
	}
	return cp
}

// SearchBudgetConfig defines a spending cap and reset window for a search provider.
type SearchBudgetConfig struct {
	MaxLimit      float64   `json:"max_limit"`                 // Maximum spend in USD
	ResetDuration string    `json:"reset_duration"`            // e.g. "1h", "1d", "1w", "1M", "1Y"
	CurrentUsage  float64   `json:"current_usage"`             // Current spend in USD within the window
	LastReset     time.Time `json:"last_reset,omitempty"`      // Window start timestamp
	CostPerSearch *float64  `json:"cost_per_search,omitempty"` // Flat USD cost per search request for service providers
}

// SearchRateLimitConfig defines a request rate limit and reset window for a search provider.
type SearchRateLimitConfig struct {
	RequestMaxLimit      int64     `json:"request_max_limit"`      // Maximum number of search requests
	RequestResetDuration string    `json:"request_reset_duration"` // e.g. "1m", "1h", "1d", "1w", "1M"
	RequestCurrentUsage  int64     `json:"request_current_usage"`  // Current request count within the window
	RequestLastReset     time.Time `json:"request_last_reset,omitempty"`
}

// SearchProviderConfig describes a configured search provider in Bifrost.
type SearchProviderConfig struct {
	Name           string                 `json:"name"`                      // Unique identifier (e.g. "tavily", "exa", "gemini-search")
	Description    string                 `json:"description,omitempty"`     // Optional human-readable description
	Type           SearchProviderType     `json:"type"`                      // "service" (legacy "llm" tolerated on read only)
	Enabled        *bool                  `json:"enabled,omitempty"`         // nil or true = active
	ServiceType    SearchServiceType      `json:"service_type,omitempty"`    // "tavily" | "exa" | "brave" when Type == "service"
	BaseURL        string                 `json:"base_url,omitempty"`        // Optional custom base URL for service providers
	TimeoutSeconds int                    `json:"timeout_seconds,omitempty"` // Per-provider HTTP timeout in seconds (default 30, range 1-300)
	Keys           []SearchKey            `json:"keys,omitempty"`            // API keys when Type == "service"
	LLMProvider    ModelProvider          `json:"llm_provider,omitempty"`    // Bifrost provider name when Type == "llm"
	Models         []string               `json:"models,omitempty"`          // Search-capable models on LLMProvider when Type == "llm"
	Budget         *SearchBudgetConfig    `json:"budget,omitempty"`          // Optional spend cap
	RateLimit      *SearchRateLimitConfig `json:"rate_limit,omitempty"`      // Optional request rate cap
	CreatedAt      time.Time              `json:"created_at,omitempty"`
	UpdatedAt      time.Time              `json:"updated_at,omitempty"`
}

// EffectiveTimeoutSeconds returns TimeoutSeconds when configured (> 0) or the default 30 seconds.
func (c *SearchProviderConfig) EffectiveTimeoutSeconds() int {
	if c == nil || c.TimeoutSeconds <= 0 {
		return 30
	}
	return c.TimeoutSeconds
}

// EnabledValue returns true unless Enabled is explicitly false.
func (c *SearchProviderConfig) EnabledValue() bool {
	if c == nil {
		return false
	}
	return c.Enabled == nil || *c.Enabled
}

// Clone returns a deep copy of SearchProviderConfig.
func (c *SearchProviderConfig) Clone() *SearchProviderConfig {
	if c == nil {
		return nil
	}
	cp := *c
	if c.Enabled != nil {
		b := *c.Enabled
		cp.Enabled = &b
	}
	if len(c.Keys) > 0 {
		cp.Keys = make([]SearchKey, len(c.Keys))
		for i := range c.Keys {
			cp.Keys[i] = c.Keys[i].Clone()
		}
	}
	if len(c.Models) > 0 {
		cp.Models = append([]string(nil), c.Models...)
	}
	if c.Budget != nil {
		b := *c.Budget
		if c.Budget.CostPerSearch != nil {
			cost := *c.Budget.CostPerSearch
			b.CostPerSearch = &cost
		}
		cp.Budget = &b
	}
	if c.RateLimit != nil {
		rl := *c.RateLimit
		cp.RateLimit = &rl
	}
	return &cp
}

// Redacted returns a copy of SearchProviderConfig with all secret values masked.
func (c *SearchProviderConfig) Redacted() *SearchProviderConfig {
	cp := c.Clone()
	if cp == nil {
		return nil
	}
	for i := range cp.Keys {
		cp.Keys[i] = cp.Keys[i].Redacted()
	}
	return cp
}

// Validate checks that the SearchProviderConfig is well-formed.
func (c *SearchProviderConfig) Validate() error {
	if c == nil {
		return fmt.Errorf("search provider config is required")
	}
	name := strings.TrimSpace(c.Name)
	if !ValidRelayName(name) {
		return fmt.Errorf("search provider name %q must be 1-64 characters of [A-Za-z0-9._-]", c.Name)
	}
	c.Name = name
	switch c.Type {
	case SearchProviderTypeLLM:
		if strings.TrimSpace(string(c.LLMProvider)) == "" {
			return fmt.Errorf("llm_provider is required when type is 'llm'")
		}
		cleaned := make([]string, 0, len(c.Models))
		seen := make(map[string]struct{}, len(c.Models))
		for _, m := range c.Models {
			m = strings.TrimSpace(m)
			if m == "" {
				continue
			}
			if _, ok := seen[m]; !ok {
				seen[m] = struct{}{}
				cleaned = append(cleaned, m)
			}
		}
		if len(cleaned) == 0 {
			return fmt.Errorf("at least one model is required when type is 'llm'")
		}
		c.Models = cleaned
		c.Keys = nil
	case SearchProviderTypeService:
		switch c.ServiceType {
		case SearchServiceTavily, SearchServiceExa, SearchServiceBrave:
		default:
			return fmt.Errorf("service_type must be 'tavily', 'exa', or 'brave' when type is 'service'")
		}
		if len(c.Keys) == 0 {
			return fmt.Errorf("at least one API key is required when type is 'service'")
		}
		if c.TimeoutSeconds < 0 || c.TimeoutSeconds > 300 {
			return fmt.Errorf("timeout_seconds must be between 1 and 300")
		}
		for i := range c.Keys {
			if strings.TrimSpace(c.Keys[i].Name) == "" {
				return fmt.Errorf("key %d name is required", i+1)
			}
			if c.Keys[i].Weight <= 0 {
				c.Keys[i].Weight = 1
			}
			if c.Keys[i].Priority < 0 {
				return fmt.Errorf("key %d priority must be >= 0", i+1)
			}
		}
	default:
		return fmt.Errorf("type must be 'llm' or 'service'")
	}
	if c.Budget != nil {
		if c.Budget.MaxLimit <= 0 {
			return fmt.Errorf("budget max_limit must be greater than 0")
		}
		if strings.TrimSpace(c.Budget.ResetDuration) == "" {
			return fmt.Errorf("budget reset_duration is required")
		}
	}
	if c.RateLimit != nil {
		if c.RateLimit.RequestMaxLimit <= 0 {
			return fmt.Errorf("rate_limit request_max_limit must be greater than 0")
		}
		if strings.TrimSpace(c.RateLimit.RequestResetDuration) == "" {
			return fmt.Errorf("rate_limit request_reset_duration is required")
		}
	}
	return nil
}

// SearchRoutingTarget is one candidate target inside a SearchRoutingRule.
type SearchRoutingTarget struct {
	TargetType string  `json:"target_type,omitempty"` // "service" | "llm" (inferred if omitted)
	Provider   string  `json:"provider"`              // SearchProviderConfig.Name or ModelProvider name
	Model      string  `json:"model,omitempty"`       // Model name when target is an LLM search provider
	KeyID      string  `json:"key_id,omitempty"`      // Optional key pin for service or LLM providers
	Weight     float64 `json:"weight"`                // Probability weight for weighted/adaptive strategies
	Priority   int     `json:"priority,omitempty"`    // Rank (>= 1, lower = higher precedence) for priority strategy
}

// EffectiveTargetType returns TargetType normalized to lowercase, or "" when unspecified.
func (t SearchRoutingTarget) EffectiveTargetType() string {
	switch strings.ToLower(strings.TrimSpace(t.TargetType)) {
	case SearchTargetTypeService:
		return SearchTargetTypeService
	case SearchTargetTypeLLM:
		return SearchTargetTypeLLM
	default:
		return ""
	}
}

// SearchRoutingFallback is one fallback entry in a SearchRoutingRule's fallback chain.
type SearchRoutingFallback struct {
	TargetType string `json:"target_type,omitempty"` // "service" | "llm" (inferred if omitted)
	Provider   string `json:"provider"`              // SearchProviderConfig.Name or ModelProvider name
	Model      string `json:"model,omitempty"`       // Optional model name for LLM search providers
	KeyID      string `json:"key_id,omitempty"`      // Optional key pin for service or LLM providers
}

// EffectiveTargetType returns TargetType normalized to lowercase, or "" when unspecified.
func (f SearchRoutingFallback) EffectiveTargetType() string {
	switch strings.ToLower(strings.TrimSpace(f.TargetType)) {
	case SearchTargetTypeService:
		return SearchTargetTypeService
	case SearchTargetTypeLLM:
		return SearchTargetTypeLLM
	default:
		return ""
	}
}

// SearchRoutingRule defines a rule for routing search requests across search providers.
type SearchRoutingRule struct {
	ID            string                  `json:"id"`
	Name          string                  `json:"name"`
	Description   string                  `json:"description,omitempty"`
	Enabled       bool                    `json:"enabled"`
	CelExpression string                  `json:"cel_expression"`
	Strategy      string                  `json:"strategy"` // "priority" | "weighted" | "adaptive"
	Targets       []SearchRoutingTarget   `json:"targets"`
	Fallbacks     []SearchRoutingFallback `json:"fallbacks,omitempty"`
	Scope         string                  `json:"scope"`              // "global" | "virtual_key" | "team" | "customer" | "user"
	ScopeID       *string                 `json:"scope_id,omitempty"` // nil when Scope == "global"
	Priority      int                     `json:"priority"`           // Lower = evaluated first
	Query         map[string]any          `json:"query,omitempty"`    // Visual rule builder state
	CreatedAt     time.Time               `json:"created_at"`
	UpdatedAt     time.Time               `json:"updated_at"`
}

// BifrostSearchRequest is the unified request payload for POST /v1/search and gateway web_search.
type BifrostSearchRequest struct {
	Query          string   `json:"query"`                     // Search query string (required)
	Provider       string   `json:"provider,omitempty"`        // Optional explicit search provider override
	Model          string   `json:"model,omitempty"`           // Optional explicit model override for LLM search
	MaxResults     int      `json:"max_results,omitempty"`     // Maximum results to return (default 5)
	SearchDepth    string   `json:"search_depth,omitempty"`    // "basic" (default) or "advanced"
	Topic          string   `json:"topic,omitempty"`           // "general" (default) or "news"
	TimeRange      string   `json:"time_range,omitempty"`      // "day" | "week" | "month" | "year"
	IncludeAnswer  *bool    `json:"include_answer,omitempty"`  // Whether to include synthesized answer
	IncludeDomains []string `json:"include_domains,omitempty"` // Domain allowlist
	ExcludeDomains []string `json:"exclude_domains,omitempty"` // Domain blocklist
	Country        string   `json:"country,omitempty"`         // Optional ISO country code for localized search
}

// SearchResultItem is one normalized search result entry.
type SearchResultItem struct {
	Title         string  `json:"title"`
	URL           string  `json:"url"`
	Content       string  `json:"content"`
	Score         float64 `json:"score,omitempty"`
	PublishedDate string  `json:"published_date,omitempty"`
}

// SearchUsage tracks token and request consumption for a search call.
type SearchUsage struct {
	SearchRequests int     `json:"search_requests"`
	InputTokens    int     `json:"input_tokens,omitempty"`
	OutputTokens   int     `json:"output_tokens,omitempty"`
	TotalTokens    int     `json:"total_tokens,omitempty"`
	Cost           float64 `json:"cost,omitempty"`
}

// BifrostSearchResponse is the unified response returned by POST /v1/search.
type BifrostSearchResponse struct {
	Query           string             `json:"query"`
	Provider        string             `json:"provider"`                  // Search provider that served the request
	ServiceType     string             `json:"service_type,omitempty"`    // "llm" | "tavily" | "exa" | "brave"
	Model           string             `json:"model,omitempty"`           // Populated when served by an LLM search provider
	Answer          string             `json:"answer,omitempty"`          // Synthesized answer if available
	Results         []SearchResultItem `json:"results"`                   // Normalized web search results
	MatchedRuleID   string             `json:"matched_rule_id,omitempty"` // Search routing rule ID if matched
	MatchedRuleName string             `json:"matched_rule_name,omitempty"`
	FallbackIndex   int                `json:"fallback_index"` // 0 = primary target succeeded, >0 = fallback index
	LatencyMs       int64              `json:"latency_ms"`
	Usage           SearchUsage        `json:"usage"`
}
