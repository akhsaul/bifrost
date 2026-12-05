package circuitbreaker

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
)

// Plugin implements LLMPlugin and provides KeyPoolFilter functionality.
type Plugin struct {
	config         Config
	store          Store
	customPatterns []*regexp.Regexp
	mu             sync.RWMutex
}

// New creates a new Circuit Breaker plugin with the provided config and optional store.
func New(config Config, store Store) (*Plugin, error) {
	if store == nil {
		store = NewMemoryStore()
	}

	// Default fallback cooldown to 5 hours if not set
	if config.DefaultCooldown.D() <= 0 {
		config.DefaultCooldown = schemas.Duration(5 * time.Hour)
	}

	var compiledPatterns []*regexp.Regexp
	for _, pattern := range config.ErrorPatterns {
		if pattern != "" {
			re, err := regexp.Compile(pattern)
			if err != nil {
				return nil, err
			}
			compiledPatterns = append(compiledPatterns, re)
		}
	}

	return &Plugin{
		config:         config,
		store:          store,
		customPatterns: compiledPatterns,
	}, nil
}

// GetName returns the plugin name.
func (p *Plugin) GetName() string {
	return PluginName
}

// Cleanup frees resources while preserving the store across non-destructive plugin reloads.
func (p *Plugin) Cleanup() error {
	return nil
}

// GetStore returns the underlying Store.
func (p *Plugin) GetStore() Store {
	return p.store
}

// PreRequestHook is a no-op for this plugin.
func (p *Plugin) PreRequestHook(_ *schemas.BifrostContext, _ *schemas.BifrostRequest) error {
	return nil
}

// PreLLMHook is a no-op for this plugin (filtering happens in KeyPoolFilter).
func (p *Plugin) PreLLMHook(_ *schemas.BifrostContext, req *schemas.BifrostRequest) (*schemas.BifrostRequest, *schemas.LLMPluginShortCircuit, error) {
	return req, nil, nil
}

// PostLLMHook inspects both AttemptTrail and any terminal bifrostErr synchronously, tripping
// per-key rate-limit/quota failures (passive_429) and key-wide credential failures (auth_error).
func (p *Plugin) PostLLMHook(ctx *schemas.BifrostContext, resp *schemas.BifrostResponse, bifrostErr *schemas.BifrostError) (*schemas.BifrostResponse, *schemas.BifrostError, error) {
	var requestType schemas.RequestType
	var provider schemas.ModelProvider
	var model string

	if resp != nil {
		if ef := resp.GetExtraFields(); ef != nil {
			requestType = ef.RequestType
			provider = ef.Provider
			model = ef.ResolvedModelUsed
			if model == "" {
				model = ef.OriginalModelRequested
			}
		}
	}
	if bifrostErr != nil {
		if requestType == "" {
			requestType = bifrostErr.ExtraFields.RequestType
		}
		if provider == "" {
			provider = bifrostErr.ExtraFields.Provider
		}
		if model == "" {
			model = bifrostErr.ExtraFields.ResolvedModelUsed
			if model == "" {
				model = bifrostErr.ExtraFields.OriginalModelRequested
			}
		}
	}
	if ctx != nil {
		if provider == "" {
			if pVal, ok := ctx.Value(schemas.BifrostContextKeyRequestedProvider).(schemas.ModelProvider); ok {
				provider = pVal
			} else if pStr, ok := ctx.Value(schemas.BifrostContextKeyRequestedProvider).(string); ok {
				provider = schemas.ModelProvider(pStr)
			}
		}
		if model == "" {
			model = bifrost.GetStringFromContext(ctx, schemas.BifrostContextKeyRequestedModel)
		}
	}

	now := time.Now()
	isStream := bifrost.IsStreamRequestType(requestType)
	inspectTrail := !isStream || (ctx != nil && bifrost.IsFinalChunk(ctx)) || bifrostErr != nil
	trippedSeen := make(map[string]struct{})

	if inspectTrail && ctx != nil {
		if trail, ok := ctx.Value(schemas.BifrostContextKeyAttemptTrail).([]schemas.KeyAttemptRecord); ok && len(trail) > 0 {
			for i, rec := range trail {
				if rec.KeyID == "" || rec.StatusCode == nil {
					continue
				}
				code := *rec.StatusCode
				switch {
				case rec.FailureClass == schemas.FailureClassRateLimit || code == 429:
					var errForCooldown *schemas.BifrostError
					reasonStr := "rate_limit_exceeded"
					if rec.FailReason != nil && *rec.FailReason != "" {
						reasonStr = *rec.FailReason
					}
					if i == len(trail)-1 && bifrostErr != nil {
						errForCooldown = bifrostErr
						if msg := bifrostErr.GetErrorString(); msg != "" {
							reasonStr = msg
						}
					}
					cooldown := p.resolveCooldown(rec.KeyID, provider, model, errForCooldown, now)
					if rec.RetryAfter > 0 {
						cooldown = time.Duration(rec.RetryAfter) * time.Millisecond
					}
					p.store.TripWithReason(rec.KeyID, provider, model, TripReasonPassive429, now.Add(cooldown), reasonStr, code)
					trippedSeen[rec.KeyID+"\x00"+model+"\x00"+string(TripReasonPassive429)] = struct{}{}

				case rec.FailureClass == schemas.FailureClassCredential || code == 401:
					reasonStr := "authentication_error"
					if rec.FailReason != nil && *rec.FailReason != "" {
						reasonStr = *rec.FailReason
					}
					p.store.TripWithReason(rec.KeyID, provider, "*", TripReasonAuthError, now.Add(p.config.DefaultCooldown.D()), reasonStr, code)
					trippedSeen[rec.KeyID+"\x00*\x00"+string(TripReasonAuthError)] = struct{}{}
				}
			}
		}
	}

	if bifrostErr == nil {
		return resp, bifrostErr, nil
	}

	keyID := bifrostErr.ExtraFields.RoutingInfo.KeyID
	if keyID == "" {
		keyID = bifrost.GetStringFromContext(ctx, schemas.BifrostContextKeySelectedKeyID)
	}
	if keyID == "" {
		return resp, bifrostErr, nil
	}

	statusCode := 0
	if bifrostErr.StatusCode != nil {
		statusCode = *bifrostErr.StatusCode
	}
	class := bifrost.ClassifyFailure(bifrostErr)
	if class == schemas.FailureClassCredential || statusCode == 401 {
		dedupKey := keyID + "\x00*\x00" + string(TripReasonAuthError)
		if _, seen := trippedSeen[dedupKey]; !seen {
			p.store.TripWithReason(keyID, provider, "*", TripReasonAuthError, now.Add(p.config.DefaultCooldown.D()), bifrostErr.GetErrorString(), statusCode)
		}
		return resp, bifrostErr, nil
	}

	if IsRateLimitOrQuotaExceeded(bifrostErr, p.customPatterns) {
		dedupKey := keyID + "\x00" + model + "\x00" + string(TripReasonPassive429)
		if _, seen := trippedSeen[dedupKey]; !seen {
			cooldown := p.resolveCooldown(keyID, provider, model, bifrostErr, now)
			p.store.TripWithReason(keyID, provider, model, TripReasonPassive429, now.Add(cooldown), bifrostErr.GetErrorString(), statusCode)
		}
	}

	return resp, bifrostErr, nil
}

// resolveCooldown determines the duration using the hierarchy:
// 1. Dynamic retry-after/reset time from error
// 2. Per-key/model static config
// 3. Global default cooldown (5h)
func (p *Plugin) resolveCooldown(keyID string, provider schemas.ModelProvider, model string, bifrostErr *schemas.BifrostError, now time.Time) time.Duration {
	// 1. Dynamic check from error
	if dyn, ok := ParseCooldownDuration(bifrostErr, now); ok && dyn > 0 {
		return dyn
	}

	// 2. Per-key static config check
	for _, kc := range p.config.KeyConfigs {
		if (kc.KeyID == "" || kc.KeyID == keyID) &&
			(kc.Provider == "" || kc.Provider == provider) &&
			(kc.Model == "" || kc.Model == model) {
			if kc.Cooldown.D() > 0 {
				return kc.Cooldown.D()
			}
		}
	}

	// 3. Fallback to default config
	return p.config.DefaultCooldown.D()
}

// SyncQuota actively probes GetKeyQuotaSummary for the given provider key, caches the summary
// in the store, and trips/clears TripReasonQuotaExhausted while preserving passive_429 cooldowns.
func (p *Plugin) SyncQuota(ctx *schemas.BifrostContext, prov schemas.Provider, key schemas.Key) (*schemas.KeyQuotaSummary, error) {
	quotaProvider, ok := prov.(schemas.QuotaInfoProvider)
	if !ok {
		return nil, fmt.Errorf("provider %s does not support active quota info probing", prov.GetProviderKey())
	}

	summary, bifrostErr := quotaProvider.GetKeyQuotaSummary(ctx, key)
	if bifrostErr != nil {
		statusCode := 0
		if bifrostErr.StatusCode != nil {
			statusCode = *bifrostErr.StatusCode
		}
		if bifrost.ClassifyFailure(bifrostErr) == schemas.FailureClassCredential || statusCode == 401 || statusCode == 403 {
			now := time.Now()
			p.store.TripWithReason(key.ID, prov.GetProviderKey(), "*", TripReasonAuthError, now.Add(p.config.DefaultCooldown.D()), bifrostErr.GetErrorString(), statusCode)
		}
		return nil, fmt.Errorf("failed to fetch quota summary from provider: %s", bifrostErr.GetErrorString())
	}
	if summary == nil {
		return nil, nil
	}

	providerKey := prov.GetProviderKey()
	p.store.SetQuotaSummary(providerKey, key.ID, summary)

	now := time.Now()
	defaultReset := now.Add(p.config.DefaultCooldown.D())

	if strings.Contains(summary.Description, "VALIDATION_REQUIRED") {
		p.store.TripWithReason(key.ID, providerKey, "*", TripReasonAuthError, defaultReset, summary.Description, 403)
	}

	if strings.Contains(summary.Description, "VALIDATION_REQUIRED") {
		p.store.TripWithReason(key.ID, providerKey, "*", TripReasonAuthError, defaultReset, summary.Description, 403)
	}

	if len(summary.Models) > 0 {
		p.store.ResetReason(key.ID, providerKey, "*", TripReasonQuotaExhausted)
		for modelID, info := range summary.Models {
			if info.IsLimited || info.RemainingFraction <= 0 {
				resetTime := defaultReset
				if !info.ResetTime.IsZero() {
					resetTime = info.ResetTime
				} else if info.ResetAfter > 0 {
					resetTime = now.Add(info.ResetAfter)
				}
				p.store.TripWithReason(key.ID, providerKey, modelID, TripReasonQuotaExhausted, resetTime, "Active quota probe: limit reached", 429)
			} else if info.RemainingFraction > 0 && !info.IsLimited {
				p.store.ResetReason(key.ID, providerKey, modelID, TripReasonQuotaExhausted)
			}
		}
		return summary, nil
	}

	// Fallback when summary.Models is empty: check QuotaGroup buckets for exhausted quota.
	if len(summary.Groups) > 0 {
		anyExhausted := false
		var exhaustedReset time.Time
		for _, grp := range summary.Groups {
			for _, bucket := range grp.Buckets {
				if bucket.RemainingFraction <= 0 {
					anyExhausted = true
					if bucket.ResetTime.After(exhaustedReset) {
						exhaustedReset = bucket.ResetTime
					}
				}
			}
		}
		if anyExhausted {
			if exhaustedReset.IsZero() {
				exhaustedReset = defaultReset
			}
			p.store.TripWithReason(key.ID, providerKey, "*", TripReasonQuotaExhausted, exhaustedReset, "Active quota probe: bucket quota exhausted", 429)
		} else {
			p.store.ResetReason(key.ID, providerKey, "*", TripReasonQuotaExhausted)
		}
	}

	return summary, nil
}

// SyncKeyQuota delegates to SyncQuota. Kept for backwards compatibility.
func (p *Plugin) SyncKeyQuota(ctx *schemas.BifrostContext, prov schemas.Provider, key schemas.Key) (*schemas.KeyQuotaSummary, error) {
	return p.SyncQuota(ctx, prov, key)
}

// SyncModelQuota delegates to SyncQuota and returns summary.Models (falling back to GetModelsQuota
// when a provider leaves summary.Models empty). Kept for backwards compatibility.
func (p *Plugin) SyncModelQuota(ctx *schemas.BifrostContext, prov schemas.Provider, key schemas.Key) (map[string]schemas.ModelQuotaInfo, error) {
	summary, err := p.SyncQuota(ctx, prov, key)
	if err != nil {
		return nil, err
	}
	if summary != nil && len(summary.Models) > 0 {
		return summary.Models, nil
	}

	quotaProvider, ok := prov.(schemas.QuotaInfoProvider)
	if !ok {
		return nil, fmt.Errorf("provider %s does not support active quota info probing", prov.GetProviderKey())
	}
	modelsQuota, bifrostErr := quotaProvider.GetModelsQuota(ctx, key)
	if bifrostErr != nil {
		return nil, fmt.Errorf("failed to fetch models quota from provider: %s", bifrostErr.GetErrorString())
	}

	providerKey := prov.GetProviderKey()
	p.store.ResetReason(key.ID, providerKey, "*", TripReasonQuotaExhausted)
	now := time.Now()
	for modelID, info := range modelsQuota {
		if info.IsLimited || info.RemainingFraction <= 0 {
			resetTime := now.Add(p.config.DefaultCooldown.D())
			if !info.ResetTime.IsZero() {
				resetTime = info.ResetTime
			} else if info.ResetAfter > 0 {
				resetTime = now.Add(info.ResetAfter)
			}
			p.store.TripWithReason(key.ID, providerKey, modelID, TripReasonQuotaExhausted, resetTime, "Active quota probe: limit reached", 429)
		} else if info.RemainingFraction > 0 {
			p.store.ResetReason(key.ID, providerKey, modelID, TripReasonQuotaExhausted)
		}
	}

	return modelsQuota, nil
}

// KeyPoolFilter returns a KeyPoolFilter function that filters out tripped keys for the requested model.
func (p *Plugin) KeyPoolFilter() schemas.KeyPoolFilter {
	return func(ctx *schemas.BifrostContext, provider schemas.ModelProvider, model string, keys []schemas.Key) ([]schemas.Key, error) {
		if len(keys) == 0 {
			return keys, nil
		}

		now := time.Now()
		eligible := make([]schemas.Key, 0, len(keys))
		for _, k := range keys {
			if k.Enabled != nil && !*k.Enabled {
				continue
			}
			if !p.store.IsTripped(k.ID, provider, model, now) {
				eligible = append(eligible, k)
			}
		}

		return eligible, nil
	}
}
