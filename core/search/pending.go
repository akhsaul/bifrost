package search

import (
	"container/list"
	"sync"
	"time"

	"github.com/maximhq/bifrost/core/schemas"
)

const (
	defaultPendingMaxEntries = 10000
	defaultPendingTTL        = 10 * time.Minute
)

// PendingWebSearchCall holds one executed web_search call and its formatted tool result
// waiting to be spliced back into the LLM conversation on the client's follow-up turn.
type PendingWebSearchCall struct {
	Call   schemas.ChatAssistantMessageToolCall
	Result *schemas.ChatMessage
}

// PendingMultiToolSearch stores completed web_search calls emitted alongside client
// non-search tools during a single assistant turn.
type PendingMultiToolSearch struct {
	WebSearchCalls []PendingWebSearchCall
	CreatedAt      time.Time
}

type pendingEntry struct {
	key  string
	data *PendingMultiToolSearch
}

// PendingSearchManager is a bounded, TTL-evicting in-memory store for cross-turn
// multi-tool web search results. State lives here rather than in BifrostContext.
type PendingSearchManager struct {
	mu         sync.Mutex
	maxEntries int
	ttl        time.Duration
	now        func() time.Time
	items      map[string]*list.Element
	order      *list.List // front = newest, back = oldest
}

// NewPendingSearchManager constructs a PendingSearchManager with the default bounds
// (max 10,000 entries, 10-minute TTL).
func NewPendingSearchManager() *PendingSearchManager {
	return newPendingSearchManagerWithConfig(defaultPendingMaxEntries, defaultPendingTTL, time.Now)
}

func newPendingSearchManagerWithConfig(maxEntries int, ttl time.Duration, nowFn func() time.Time) *PendingSearchManager {
	if maxEntries <= 0 {
		maxEntries = defaultPendingMaxEntries
	}
	if ttl <= 0 {
		ttl = defaultPendingTTL
	}
	if nowFn == nil {
		nowFn = time.Now
	}
	return &PendingSearchManager{
		maxEntries: maxEntries,
		ttl:        ttl,
		now:        nowFn,
		items:      make(map[string]*list.Element),
		order:      list.New(),
	}
}

// Store associates completed web_search calls with each non-search tool call ID emitted
// in the same assistant turn so any matching tool result on the next turn can consume them.
// All provided keys share the same PendingMultiToolSearch record and consuming via one key
// removes all sibling keys for that turn so the search result is spliced once.
func (m *PendingSearchManager) Store(nonSearchToolCallIDs []string, calls []PendingWebSearchCall) {
	if m == nil || len(nonSearchToolCallIDs) == 0 || len(calls) == 0 {
		return
	}
	now := m.now()
	copiedCalls := make([]PendingWebSearchCall, len(calls))
	copy(copiedCalls, calls)
	record := &PendingMultiToolSearch{
		WebSearchCalls: copiedCalls,
		CreatedAt:      now,
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.evictExpiredLocked(now)

	for _, id := range nonSearchToolCallIDs {
		if id == "" {
			continue
		}
		if existing, ok := m.items[id]; ok {
			existing.Value.(*pendingEntry).data = record
			m.order.MoveToFront(existing)
			continue
		}
		for len(m.items) >= m.maxEntries {
			oldest := m.order.Back()
			if oldest == nil {
				break
			}
			ent := oldest.Value.(*pendingEntry)
			delete(m.items, ent.key)
			m.order.Remove(oldest)
		}
		elem := m.order.PushFront(&pendingEntry{key: id, data: record})
		m.items[id] = elem
	}
}

// Consume looks up and removes the pending web_search calls matching any of toolCallIDs.
// Returns nil if no unexpired entry matches.
func (m *PendingSearchManager) Consume(toolCallIDs []string) []PendingWebSearchCall {
	if m == nil || len(toolCallIDs) == 0 {
		return nil
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.evictExpiredLocked(now)

	var matched *PendingMultiToolSearch
	for _, id := range toolCallIDs {
		if id == "" {
			continue
		}
		if elem, ok := m.items[id]; ok {
			ent := elem.Value.(*pendingEntry)
			matched = ent.data
			break
		}
	}
	if matched == nil {
		return nil
	}

	// Remove all keys pointing to the same turn record so sibling tool call IDs don't re-trigger.
	for k, elem := range m.items {
		if elem.Value.(*pendingEntry).data == matched {
			delete(m.items, k)
			m.order.Remove(elem)
		}
	}
	return matched.WebSearchCalls
}

// Len returns the current number of active index keys (useful for tests/metrics).
func (m *PendingSearchManager) Len() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.items)
}

func (m *PendingSearchManager) evictExpiredLocked(now time.Time) {
	for {
		back := m.order.Back()
		if back == nil {
			return
		}
		ent := back.Value.(*pendingEntry)
		if now.Sub(ent.data.CreatedAt) < m.ttl {
			return
		}
		delete(m.items, ent.key)
		m.order.Remove(back)
	}
}
