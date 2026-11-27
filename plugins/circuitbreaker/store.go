package circuitbreaker

import (
	"sort"
	"sync"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

// Store defines the storage abstraction for circuit breaker trip statuses and cached quota summaries.
type Store interface {
	// Trip marks a key+model as tripped until resetTime (defaults to passive_429).
	Trip(keyID string, provider schemas.ModelProvider, model string, resetTime time.Time, reason string, statusCode int)
	// TripWithReason marks a key+model cause (passive_429, quota_exhausted, auth_error) as tripped until resetTime.
	TripWithReason(keyID string, provider schemas.ModelProvider, model string, tripReason TripReason, resetTime time.Time, reason string, statusCode int)
	// IsTripped checks if a key+model (or its wildcard "*") is currently tripped at time `now`.
	IsTripped(keyID string, provider schemas.ModelProvider, model string, now time.Time) bool
	// GetStatus returns the merged breaker status for a key+model, if tripped and active.
	GetStatus(keyID string, provider schemas.ModelProvider, model string, now time.Time) (*BreakerStatus, bool)
	// Reset manually clears all causes on a tripped key+model.
	Reset(keyID string, provider schemas.ModelProvider, model string)
	// ResetReason clears a specific trip cause on a key+model while keeping other active causes intact.
	ResetReason(keyID string, provider schemas.ModelProvider, model string, tripReason TripReason)
	// ResetKey clears all tripped slots (model-specific and "*") for a provider key.
	ResetKey(keyID string, provider schemas.ModelProvider)
	// ResetAll clears all tripped states and cached quota summaries.
	ResetAll()
	// GetAllTripped returns all currently tripped entries with merged dual-cause metadata.
	GetAllTripped(now time.Time) []BreakerStatus
	// SetQuotaSummary caches a provider key's quota summary.
	SetQuotaSummary(provider schemas.ModelProvider, keyID string, summary *schemas.KeyQuotaSummary)
	// GetQuotaSummaries returns all cached quota summaries sorted by (provider, key_id).
	GetQuotaSummaries() []schemas.KeyQuotaSummary
	// PruneQuotaSummaries removes cached summaries whose "provider::keyID" key is absent from activeKeys.
	PruneQuotaSummaries(activeKeys map[string]struct{})
}

// MemoryStore implements an in-memory Store with thread-safe access and automatic cleanup.
type MemoryStore struct {
	mu        sync.RWMutex
	entries   map[string]*DualCauseRecord
	summaries map[string]schemas.KeyQuotaSummary
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		entries:   make(map[string]*DualCauseRecord),
		summaries: make(map[string]schemas.KeyQuotaSummary),
	}
}

func makeStoreKey(keyID string, provider schemas.ModelProvider, model string) string {
	return keyID + "::" + string(provider) + "::" + model
}

func makeSummaryKey(provider schemas.ModelProvider, keyID string) string {
	return string(provider) + "::" + keyID
}

func (m *MemoryStore) Trip(keyID string, provider schemas.ModelProvider, model string, resetTime time.Time, reason string, statusCode int) {
	m.TripWithReason(keyID, provider, model, TripReasonPassive429, resetTime, reason, statusCode)
}

func (m *MemoryStore) TripWithReason(keyID string, provider schemas.ModelProvider, model string, tripReason TripReason, resetTime time.Time, reason string, statusCode int) {
	if tripReason == "" {
		tripReason = TripReasonPassive429
	}
	now := time.Now()

	m.mu.Lock()
	defer m.mu.Unlock()

	k := makeStoreKey(keyID, provider, model)
	rec, ok := m.entries[k]
	if !ok || rec == nil {
		rec = &DualCauseRecord{
			KeyID:    keyID,
			Model:    model,
			Provider: provider,
		}
		m.entries[k] = rec
	}

	cause := &CauseState{
		TrippedAt:  now,
		ResetTime:  resetTime,
		Reason:     reason,
		StatusCode: statusCode,
	}
	switch tripReason {
	case TripReasonQuotaExhausted:
		rec.QuotaExhausted = cause
	case TripReasonAuthError:
		rec.AuthError = cause
	default:
		rec.Passive429 = cause
	}
}

func mergeRecordStatus(rec *DualCauseRecord, now time.Time) (status BreakerStatus, active bool, hadExpired bool) {
	if rec == nil {
		return BreakerStatus{}, false, false
	}
	var reasons []TripReason
	var primary *CauseState
	var primaryReason TripReason
	var maxReset time.Time

	checkCause := func(r TripReason, st *CauseState) bool {
		if st == nil {
			return false
		}
		if !now.Before(st.ResetTime) {
			return true
		}
		reasons = append(reasons, r)
		if primary == nil {
			primary = st
			primaryReason = r
		}
		if st.ResetTime.After(maxReset) {
			maxReset = st.ResetTime
		}
		return false
	}

	// Precedence order: auth_error > passive_429 > quota_exhausted
	if checkCause(TripReasonAuthError, rec.AuthError) {
		hadExpired = true
	}
	if checkCause(TripReasonPassive429, rec.Passive429) {
		hadExpired = true
	}
	if checkCause(TripReasonQuotaExhausted, rec.QuotaExhausted) {
		hadExpired = true
	}

	if primary == nil {
		return BreakerStatus{}, false, hadExpired
	}

	return BreakerStatus{
		KeyID:      rec.KeyID,
		Model:      rec.Model,
		Provider:   rec.Provider,
		TripReason: primaryReason,
		Reasons:    reasons,
		TrippedAt:  primary.TrippedAt,
		ResetTime:  maxReset,
		Reason:     primary.Reason,
		StatusCode: primary.StatusCode,
	}, true, hadExpired
}

func pruneExpiredRecord(rec *DualCauseRecord, now time.Time) (empty bool) {
	if rec == nil {
		return true
	}
	if rec.AuthError != nil && !now.Before(rec.AuthError.ResetTime) {
		rec.AuthError = nil
	}
	if rec.Passive429 != nil && !now.Before(rec.Passive429.ResetTime) {
		rec.Passive429 = nil
	}
	if rec.QuotaExhausted != nil && !now.Before(rec.QuotaExhausted.ResetTime) {
		rec.QuotaExhausted = nil
	}
	return rec.AuthError == nil && rec.Passive429 == nil && rec.QuotaExhausted == nil
}

func (m *MemoryStore) cleanupSlot(k string, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.entries[k]; ok && pruneExpiredRecord(cur, now) {
		delete(m.entries, k)
	}
}

func (m *MemoryStore) IsTripped(keyID string, provider schemas.ModelProvider, model string, now time.Time) bool {
	exactKey := makeStoreKey(keyID, provider, model)
	wildcardKey := ""
	if model != "*" {
		wildcardKey = makeStoreKey(keyID, provider, "*")
	}

	m.mu.RLock()
	_, exactActive, exactExpired := mergeRecordStatus(m.entries[exactKey], now)
	wildActive, wildExpired := false, false
	if wildcardKey != "" {
		_, wildActive, wildExpired = mergeRecordStatus(m.entries[wildcardKey], now)
	}
	m.mu.RUnlock()

	if exactExpired {
		m.cleanupSlot(exactKey, now)
	}
	if wildExpired {
		m.cleanupSlot(wildcardKey, now)
	}
	return exactActive || wildActive
}

func (m *MemoryStore) GetStatus(keyID string, provider schemas.ModelProvider, model string, now time.Time) (*BreakerStatus, bool) {
	exactKey := makeStoreKey(keyID, provider, model)
	wildcardKey := ""
	if model != "*" {
		wildcardKey = makeStoreKey(keyID, provider, "*")
	}

	m.mu.RLock()
	exactStatus, exactActive, exactExpired := mergeRecordStatus(m.entries[exactKey], now)
	var wildStatus BreakerStatus
	wildActive, wildExpired := false, false
	if !exactActive && wildcardKey != "" {
		wildStatus, wildActive, wildExpired = mergeRecordStatus(m.entries[wildcardKey], now)
	}
	m.mu.RUnlock()

	if exactExpired {
		m.cleanupSlot(exactKey, now)
	}
	if wildExpired {
		m.cleanupSlot(wildcardKey, now)
	}
	if exactActive {
		return &exactStatus, true
	}
	if wildActive {
		return &wildStatus, true
	}
	return nil, false
}

func (m *MemoryStore) Reset(keyID string, provider schemas.ModelProvider, model string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.entries, makeStoreKey(keyID, provider, model))
}

func (m *MemoryStore) ResetReason(keyID string, provider schemas.ModelProvider, model string, tripReason TripReason) {
	m.mu.Lock()
	defer m.mu.Unlock()

	k := makeStoreKey(keyID, provider, model)
	rec, ok := m.entries[k]
	if !ok || rec == nil {
		return
	}
	switch tripReason {
	case TripReasonQuotaExhausted:
		rec.QuotaExhausted = nil
	case TripReasonAuthError:
		rec.AuthError = nil
	case TripReasonPassive429:
		rec.Passive429 = nil
	}
	if rec.AuthError == nil && rec.Passive429 == nil && rec.QuotaExhausted == nil {
		delete(m.entries, k)
	}
}

func (m *MemoryStore) ResetKey(keyID string, provider schemas.ModelProvider) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, rec := range m.entries {
		if rec != nil && rec.KeyID == keyID && rec.Provider == provider {
			delete(m.entries, k)
		}
	}
}

func (m *MemoryStore) ResetAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = make(map[string]*DualCauseRecord)
	m.summaries = make(map[string]schemas.KeyQuotaSummary)
}

func (m *MemoryStore) GetAllTripped(now time.Time) []BreakerStatus {
	m.mu.RLock()
	tripped := make([]BreakerStatus, 0, len(m.entries))
	for _, rec := range m.entries {
		if status, active, _ := mergeRecordStatus(rec, now); active {
			tripped = append(tripped, status)
		}
	}
	m.mu.RUnlock()

	sort.Slice(tripped, func(i, j int) bool {
		if tripped[i].Provider != tripped[j].Provider {
			return tripped[i].Provider < tripped[j].Provider
		}
		if tripped[i].KeyID != tripped[j].KeyID {
			return tripped[i].KeyID < tripped[j].KeyID
		}
		return tripped[i].Model < tripped[j].Model
	})
	return tripped
}

func (m *MemoryStore) SetQuotaSummary(provider schemas.ModelProvider, keyID string, summary *schemas.KeyQuotaSummary) {
	if summary == nil {
		return
	}
	copied := *summary
	copied.Provider = provider
	copied.KeyID = keyID
	if summary.Models != nil {
		copied.Models = make(map[string]schemas.ModelQuotaInfo, len(summary.Models))
		for k, v := range summary.Models {
			copied.Models[k] = v
		}
	}
	if summary.Groups != nil {
		copied.Groups = append([]schemas.QuotaGroup(nil), summary.Groups...)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.summaries == nil {
		m.summaries = make(map[string]schemas.KeyQuotaSummary)
	}
	m.summaries[makeSummaryKey(provider, keyID)] = copied
}

func (m *MemoryStore) GetQuotaSummaries() []schemas.KeyQuotaSummary {
	m.mu.RLock()
	out := make([]schemas.KeyQuotaSummary, 0, len(m.summaries))
	for _, s := range m.summaries {
		out = append(out, s)
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].KeyID < out[j].KeyID
	})
	return out
}

func (m *MemoryStore) PruneQuotaSummaries(activeKeys map[string]struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.summaries {
		if _, ok := activeKeys[k]; !ok {
			delete(m.summaries, k)
		}
	}
}
