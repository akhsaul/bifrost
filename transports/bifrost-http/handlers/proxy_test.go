package handlers

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
	"gorm.io/gorm"
)

type mockProxyReloader struct {
	reloads      int
	blockReloads int
}

func (m *mockProxyReloader) ReloadProxyRules(context.Context) error {
	m.reloads++
	return nil
}

func (m *mockProxyReloader) ReloadProxyBlockRules(context.Context) error {
	m.blockReloads++
	return nil
}

type mockProxyConfigStore struct {
	configstore.ConfigStore
	rules       map[string]*configstoreTables.TableProxyRule
	blockRules  map[string]*configstoreTables.TableProxyBlockRule
	virtualKeys map[string]*configstoreTables.TableVirtualKey
}

func newMockProxyConfigStore() *mockProxyConfigStore {
	return &mockProxyConfigStore{
		rules:       make(map[string]*configstoreTables.TableProxyRule),
		blockRules:  make(map[string]*configstoreTables.TableProxyBlockRule),
		virtualKeys: make(map[string]*configstoreTables.TableVirtualKey),
	}
}

func (m *mockProxyConfigStore) GetVirtualKey(_ context.Context, id string) (*configstoreTables.TableVirtualKey, error) {
	vk, ok := m.virtualKeys[id]
	if !ok {
		return nil, configstore.ErrNotFound
	}
	return vk, nil
}

func (m *mockProxyConfigStore) GetProxyRules(ctx context.Context) ([]configstoreTables.TableProxyRule, error) {
	result := make([]configstoreTables.TableProxyRule, 0, len(m.rules))
	for _, r := range m.rules {
		result = append(result, *r)
	}
	return result, nil
}

func (m *mockProxyConfigStore) GetProxyRule(ctx context.Context, id string) (*configstoreTables.TableProxyRule, error) {
	rule, exists := m.rules[id]
	if !exists {
		return nil, configstore.ErrNotFound
	}
	copied := *rule
	return &copied, nil
}

func (m *mockProxyConfigStore) CreateProxyRule(ctx context.Context, rule *configstoreTables.TableProxyRule, tx ...*gorm.DB) error {
	for _, existing := range m.rules {
		existingSID := ""
		if existing.ScopeID != nil {
			existingSID = *existing.ScopeID
		}
		ruleSID := ""
		if rule.ScopeID != nil {
			ruleSID = *rule.ScopeID
		}
		if existing.Name == rule.Name && existing.Scope == rule.Scope && existingSID == ruleSID {
			return configstore.ErrAlreadyExists
		}
	}
	if m.priorityTaken(rule) {
		return fmt.Errorf("proxy rule with priority %d %w", rule.Priority, configstore.ErrProxyRulePriorityTaken)
	}
	rule.CreatedAt = time.Now()
	rule.UpdatedAt = time.Now()
	copied := *rule
	m.rules[rule.ID] = &copied
	return nil
}

// priorityTaken reports whether another rule already holds rule's priority in its scope.
func (m *mockProxyConfigStore) priorityTaken(rule *configstoreTables.TableProxyRule) bool {
	for _, existing := range m.rules {
		sameScopeID := (existing.ScopeID == nil && rule.ScopeID == nil) ||
			(existing.ScopeID != nil && rule.ScopeID != nil && *existing.ScopeID == *rule.ScopeID)
		if existing.ID != rule.ID && existing.Scope == rule.Scope && sameScopeID && existing.Priority == rule.Priority {
			return true
		}
	}
	return false
}

func (m *mockProxyConfigStore) UpdateProxyRule(ctx context.Context, rule *configstoreTables.TableProxyRule, tx ...*gorm.DB) error {
	if _, exists := m.rules[rule.ID]; !exists {
		return configstore.ErrNotFound
	}
	if m.priorityTaken(rule) {
		return fmt.Errorf("proxy rule with priority %d %w", rule.Priority, configstore.ErrProxyRulePriorityTaken)
	}
	rule.UpdatedAt = time.Now()
	copied := *rule
	m.rules[rule.ID] = &copied
	return nil
}

func (m *mockProxyConfigStore) DeleteProxyRule(ctx context.Context, id string, tx ...*gorm.DB) error {
	if _, exists := m.rules[id]; !exists {
		return configstore.ErrNotFound
	}
	delete(m.rules, id)
	return nil
}

func (m *mockProxyConfigStore) GetProxyBlockRules(ctx context.Context) ([]configstoreTables.TableProxyBlockRule, error) {
	result := make([]configstoreTables.TableProxyBlockRule, 0, len(m.blockRules))
	for _, r := range m.blockRules {
		result = append(result, *r)
	}
	return result, nil
}

func (m *mockProxyConfigStore) GetProxyBlockRule(ctx context.Context, id string) (*configstoreTables.TableProxyBlockRule, error) {
	rule, exists := m.blockRules[id]
	if !exists {
		return nil, configstore.ErrNotFound
	}
	copied := *rule
	return &copied, nil
}

func (m *mockProxyConfigStore) CreateProxyBlockRule(ctx context.Context, rule *configstoreTables.TableProxyBlockRule, tx ...*gorm.DB) error {
	for _, existing := range m.blockRules {
		if existing.Name == rule.Name {
			return configstore.ErrAlreadyExists
		}
	}
	rule.CreatedAt = time.Now()
	rule.UpdatedAt = time.Now()
	copied := *rule
	m.blockRules[rule.ID] = &copied
	return nil
}

func (m *mockProxyConfigStore) UpdateProxyBlockRule(ctx context.Context, rule *configstoreTables.TableProxyBlockRule, tx ...*gorm.DB) error {
	if _, exists := m.blockRules[rule.ID]; !exists {
		return configstore.ErrNotFound
	}
	for _, existing := range m.blockRules {
		if existing.ID != rule.ID && existing.Name == rule.Name {
			return configstore.ErrAlreadyExists
		}
	}
	rule.UpdatedAt = time.Now()
	copied := *rule
	m.blockRules[rule.ID] = &copied
	return nil
}

func (m *mockProxyConfigStore) DeleteProxyBlockRule(ctx context.Context, id string, tx ...*gorm.DB) error {
	if _, exists := m.blockRules[id]; !exists {
		return configstore.ErrNotFound
	}
	delete(m.blockRules, id)
	return nil
}

func TestProxyHandler_CRUD(t *testing.T) {
	store := newMockProxyConfigStore()
	reloader := &mockProxyReloader{}
	handler, err := NewProxyHandler(store, reloader, nil)
	require.NoError(t, err)
	require.NotNil(t, handler)

	// 1. Create a valid proxy rule (legacy scalar shape normalized into Targets[0])
	t.Run("Create valid rule", func(t *testing.T) {
		reqBody := `{
			"name": "Route Research Agent to Zed",
			"description": "Forward research agent chat to gpt-5-nano",
			"cel_expression": "system_prompt.contains(\"Research subagent\")",
			"target_provider": "zed",
			"target_model": "gpt-5-nano",
			"priority": 1
		}`
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBody([]byte(reqBody))

		handler.createProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusCreated, ctx.Response.StatusCode())

		var created configstoreTables.TableProxyRule
		err := sonic.Unmarshal(ctx.Response.Body(), &created)
		require.NoError(t, err)
		assert.NotEmpty(t, created.ID)
		assert.Equal(t, "Route Research Agent to Zed", created.Name)
		require.NotNil(t, created.TargetProvider)
		assert.Equal(t, "zed", *created.TargetProvider)
		assert.Equal(t, "gpt-5-nano", *created.TargetModel)
		require.Len(t, created.Targets, 1)
		assert.Equal(t, 1, created.Priority)
		assert.True(t, created.EnabledValue())
		assert.Equal(t, 1, reloader.reloads)
	})

	// 2. Reject invalid CEL expression
	t.Run("Reject invalid CEL expression", func(t *testing.T) {
		reqBody := `{
			"name": "Invalid CEL Rule",
			"cel_expression": "system_prompt.contains(",
			"target_provider": "zed"
		}`
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBody([]byte(reqBody))

		handler.createProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
		assert.True(t, strings.Contains(string(ctx.Response.Body()), "invalid CEL expression"))
	})

	// 3. Reject non-boolean CEL expression
	t.Run("Reject non-boolean CEL expression", func(t *testing.T) {
		reqBody := `{
			"name": "Non-boolean CEL Rule",
			"cel_expression": "system_prompt",
			"target_provider": "zed"
		}`
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBody([]byte(reqBody))

		handler.createProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
	})

	// 4. Reject missing required fields
	t.Run("Reject missing name", func(t *testing.T) {
		reqBody := `{
			"cel_expression": "true",
			"target_provider": "zed"
		}`
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBody([]byte(reqBody))

		handler.createProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
	})

	t.Run("Reject missing target_provider", func(t *testing.T) {
		reqBody := `{
			"name": "No provider",
			"cel_expression": "true"
		}`
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBody([]byte(reqBody))

		handler.createProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
	})

	// 5. List rules
	var createdID string
	t.Run("List rules", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		handler.getProxyRules(ctx)
		assert.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())

		var resp map[string]any
		err := sonic.Unmarshal(ctx.Response.Body(), &resp)
		require.NoError(t, err)
		assert.Equal(t, float64(1), resp["count"])

		rules := resp["rules"].([]any)
		require.Len(t, rules, 1)
		ruleMap := rules[0].(map[string]any)
		createdID = ruleMap["id"].(string)
	})

	// 6. Get rule by ID
	t.Run("Get rule by ID", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.SetUserValue("rule_id", createdID)
		handler.getProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())

		var rule configstoreTables.TableProxyRule
		err := sonic.Unmarshal(ctx.Response.Body(), &rule)
		require.NoError(t, err)
		assert.Equal(t, createdID, rule.ID)
		assert.Equal(t, "Route Research Agent to Zed", rule.Name)
	})

	t.Run("Get non-existent rule returns 404", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.SetUserValue("rule_id", "does-not-exist")
		handler.getProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusNotFound, ctx.Response.StatusCode())
	})

	// 7. Update rule
	t.Run("Update rule", func(t *testing.T) {
		updateBody := `{
			"name": "Updated Route Name",
			"priority": 5,
			"target_model": "gpt-5-mini"
		}`
		ctx := &fasthttp.RequestCtx{}
		ctx.SetUserValue("rule_id", createdID)
		ctx.Request.SetBody([]byte(updateBody))

		handler.updateProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())

		var updated configstoreTables.TableProxyRule
		err := sonic.Unmarshal(ctx.Response.Body(), &updated)
		require.NoError(t, err)
		assert.Equal(t, "Updated Route Name", updated.Name)
		assert.Equal(t, 5, updated.Priority)
		assert.Equal(t, "gpt-5-mini", *updated.TargetModel)
	})

	// 8. Delete rule
	t.Run("Delete rule", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.SetUserValue("rule_id", createdID)

		handler.deleteProxyRule(ctx)
		assert.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())

		// Verify deletion
		ctxGet := &fasthttp.RequestCtx{}
		ctxGet.SetUserValue("rule_id", createdID)
		handler.getProxyRule(ctxGet)
		assert.Equal(t, fasthttp.StatusNotFound, ctxGet.Response.StatusCode())
	})
}

func TestProxyHandler_MultiTargetsValidationConflictAndReload(t *testing.T) {
	store := newMockProxyConfigStore()
	store.virtualKeys["vk-1"] = &configstoreTables.TableVirtualKey{ID: "vk-1", Name: "vk-1"}
	reloader := &mockProxyReloader{}
	handler, err := NewProxyHandler(store, reloader, nil)
	require.NoError(t, err)

	// 1. Create multi-target scoped rule with body field + fallbacks + chain_rule
	reqBody := `{
		"name": "Multi Target",
		"strategy": "weighted",
		"scope": "virtual_key",
		"scope_id": "vk-1",
		"chain_rule": true,
		"cel_expression": "body[\"model\"] == \"gemini-3-flash\" && effort == \"high\"",
		"targets": [
			{"provider": "antigravity", "weight": 0.7, "ttft_timeout_ms": 2000},
			{"provider": "zed", "model": "gpt-5-nano", "weight": 0.3}
		],
		"fallbacks": ["anthropic/claude-sonnet-4"]
	}`
	ctx := &fasthttp.RequestCtx{}
	ctx.Request.SetBody([]byte(reqBody))
	handler.createProxyRule(ctx)
	require.Equal(t, fasthttp.StatusCreated, ctx.Response.StatusCode(), string(ctx.Response.Body()))

	var created configstoreTables.TableProxyRule
	require.NoError(t, sonic.Unmarshal(ctx.Response.Body(), &created))
	assert.Nil(t, created.TargetProvider)
	assert.Len(t, created.Targets, 2)
	assert.NotContains(t, string(ctx.Response.Body()), "reasoning_effort")
	assert.True(t, created.ChainRule)
	assert.Equal(t, "virtual_key", created.Scope)
	assert.Equal(t, bifrost.Ptr("vk-1"), created.ScopeID)
	assert.Equal(t, 1, reloader.reloads)

	// 2. Duplicate (name, scope, scope_id) returns 409 Conflict
	dupCtx := &fasthttp.RequestCtx{}
	dupCtx.Request.SetBody([]byte(reqBody))
	handler.createProxyRule(dupCtx)
	assert.Equal(t, fasthttp.StatusConflict, dupCtx.Response.StatusCode())

	// 3. Disallow mixed targets + target_provider on update
	mixCtx := &fasthttp.RequestCtx{}
	mixCtx.SetUserValue("rule_id", created.ID)
	mixCtx.Request.SetBody([]byte(`{"targets":[{"provider":"openai","weight":1.0}],"target_provider":"zed"}`))
	handler.updateProxyRule(mixCtx)
	assert.Equal(t, fasthttp.StatusBadRequest, mixCtx.Response.StatusCode())

	// 4. Reject reasoning_effort on proxy rule targets (create and update) and legacy target_reasoning_effort
	effCtx := &fasthttp.RequestCtx{}
	effCtx.Request.SetBody([]byte(`{"name":"Disallowed Target Effort","cel_expression":"true","targets":[{"provider":"zed","weight":1.0,"reasoning_effort":"low"}]}`))
	handler.createProxyRule(effCtx)
	assert.Equal(t, fasthttp.StatusBadRequest, effCtx.Response.StatusCode())
	assert.Contains(t, string(effCtx.Response.Body()), "reasoning_effort is not allowed")

	legacyEffCtx := &fasthttp.RequestCtx{}
	legacyEffCtx.Request.SetBody([]byte(`{"name":"Disallowed Legacy Effort","cel_expression":"true","target_provider":"zed","target_reasoning_effort":"low"}`))
	handler.createProxyRule(legacyEffCtx)
	assert.Equal(t, fasthttp.StatusBadRequest, legacyEffCtx.Response.StatusCode())
	assert.Contains(t, string(legacyEffCtx.Response.Body()), "target_reasoning_effort is not allowed")

	updEffCtx := &fasthttp.RequestCtx{}
	updEffCtx.SetUserValue("rule_id", created.ID)
	updEffCtx.Request.SetBody([]byte(`{"targets":[{"provider":"zed","weight":1.0,"reasoning_effort":"high"}]}`))
	handler.updateProxyRule(updEffCtx)
	assert.Equal(t, fasthttp.StatusBadRequest, updEffCtx.Response.StatusCode())
	assert.Contains(t, string(updEffCtx.Response.Body()), "reasoning_effort is not allowed")
}

func TestProxyBlockRulesHandler_CRUDValidationAndReload(t *testing.T) {
	store := newMockProxyConfigStore()
	reloader := &mockProxyReloader{}
	handler, err := NewProxyHandler(store, reloader, nil)
	require.NoError(t, err)

	t.Run("GET block rules initially empty", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		handler.getProxyBlockRules(ctx)
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
		var res struct {
			Rules      []configstoreTables.TableProxyBlockRule `json:"rules"`
			TotalCount int                                   `json:"total_count"`
		}
		require.NoError(t, sonic.Unmarshal(ctx.Response.Body(), &res))
		assert.Empty(t, res.Rules)
		assert.Equal(t, 0, res.TotalCount)
	})

	t.Run("POST validation rejects empty target+path and query string in path", func(t *testing.T) {
		ctx1 := &fasthttp.RequestCtx{}
		ctx1.Request.SetBodyString(`{"name":"Bad Rule","action":"block_403"}`)
		handler.createProxyBlockRule(ctx1)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx1.Response.StatusCode())

		ctx2 := &fasthttp.RequestCtx{}
		ctx2.Request.SetBodyString(`{"name":"Bad Query","endpoint_path":"/v1internal:test?alt=sse","action":"silent_204"}`)
		handler.createProxyBlockRule(ctx2)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx2.Response.StatusCode())
		assert.Equal(t, 0, reloader.blockReloads)
	})

	var createdID string
	t.Run("POST creates block rule and triggers reload", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{
			"name":"Silence Telemetry",
			"target_domain":"play.googleapis.com",
			"endpoint_path":"/log",
			"http_method":"post",
			"priority":5,
			"action":"silent_204"
		}`)
		handler.createProxyBlockRule(ctx)
		require.Equal(t, fasthttp.StatusCreated, ctx.Response.StatusCode())
		assert.Equal(t, 1, reloader.blockReloads)

		var created configstoreTables.TableProxyBlockRule
		require.NoError(t, sonic.Unmarshal(ctx.Response.Body(), &created))
		assert.NotEmpty(t, created.ID)
		assert.Equal(t, "POST", created.HTTPMethod)
		assert.Equal(t, "silent_204", created.Action)
		createdID = created.ID
	})

	t.Run("POST duplicate name returns 409 conflict", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"name":"Silence Telemetry","target_domain":"play.googleapis.com","action":"block_403"}`)
		handler.createProxyBlockRule(ctx)
		assert.Equal(t, fasthttp.StatusConflict, ctx.Response.StatusCode())
	})

	t.Run("PUT updates block rule and triggers reload", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.SetUserValue("rule_id", createdID)
		ctx.Request.SetBodyString(`{
			"name":"Silence Telemetry v2",
			"enabled":false,
			"target_domain":"*.googleapis.com",
			"endpoint_path":"/log/*",
			"action":"block_403"
		}`)
		handler.updateProxyBlockRule(ctx)
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
		assert.Equal(t, 2, reloader.blockReloads)

		var updated configstoreTables.TableProxyBlockRule
		require.NoError(t, sonic.Unmarshal(ctx.Response.Body(), &updated))
		assert.False(t, updated.EnabledValue())
		assert.Equal(t, "block_403", updated.Action)
	})

	t.Run("DELETE removes block rule and triggers reload", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.SetUserValue("rule_id", createdID)
		handler.deleteProxyBlockRule(ctx)
		require.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
		assert.Equal(t, 3, reloader.blockReloads)

		getCtx := &fasthttp.RequestCtx{}
		getCtx.SetUserValue("rule_id", createdID)
		handler.getProxyBlockRule(getCtx)
		assert.Equal(t, fasthttp.StatusNotFound, getCtx.Response.StatusCode())
	})
}

func TestProxyHandler_PriorityConflictReturns409(t *testing.T) {
	store := newMockProxyConfigStore()
	reloader := &mockProxyReloader{}
	handler, err := NewProxyHandler(store, reloader, nil)
	require.NoError(t, err)

	create := func(name string, priority int) *fasthttp.RequestCtx {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBody([]byte(fmt.Sprintf(
			`{"name":%q,"cel_expression":"true","priority":%d,"targets":[{"provider":"zed","weight":1.0}]}`, name, priority)))
		handler.createProxyRule(ctx)
		return ctx
	}

	first := create("first", 0)
	require.Equal(t, fasthttp.StatusCreated, first.Response.StatusCode(), string(first.Response.Body()))
	var firstRule configstoreTables.TableProxyRule
	require.NoError(t, sonic.Unmarshal(first.Response.Body(), &firstRule))
	second := create("second", 1)
	require.Equal(t, fasthttp.StatusCreated, second.Response.StatusCode(), string(second.Response.Body()))
	var secondRule configstoreTables.TableProxyRule
	require.NoError(t, sonic.Unmarshal(second.Response.Body(), &secondRule))
	reloadsBefore := reloader.reloads

	// Create with a taken priority is a 409 with the priority hint and does not reload.
	dup := create("third", 0)
	assert.Equal(t, fasthttp.StatusConflict, dup.Response.StatusCode())
	assert.Contains(t, string(dup.Response.Body()), "; use a different priority")

	// A duplicate name keeps the plain message.
	dupName := create("first", 5)
	assert.Equal(t, fasthttp.StatusConflict, dupName.Response.StatusCode())
	assert.NotContains(t, string(dupName.Response.Body()), "use a different priority")

	// Update into a taken priority is a 409 with the hint and does not reload.
	upd := &fasthttp.RequestCtx{}
	upd.SetUserValue("rule_id", secondRule.ID)
	upd.Request.SetBody([]byte(`{"priority":0}`))
	handler.updateProxyRule(upd)
	assert.Equal(t, fasthttp.StatusConflict, upd.Response.StatusCode())
	assert.Contains(t, string(upd.Response.Body()), "; use a different priority")
	assert.Equal(t, reloadsBefore, reloader.reloads)
	_ = firstRule
}

func TestProxyHandler_StrategyTargetPriorityValidation(t *testing.T) {
	store := newMockProxyConfigStore()
	reloader := &mockProxyReloader{}
	handler, err := NewProxyHandler(store, reloader, nil)
	require.NoError(t, err)

	// Duplicate target priority on create returns 400
	dupPrioCtx := &fasthttp.RequestCtx{}
	dupPrioCtx.Request.SetBody([]byte(`{
		"name": "Dup Priority Targets",
		"strategy": "priority",
		"cel_expression": "true",
		"targets": [
			{"provider": "openai", "priority": 2, "weight": 1},
			{"provider": "anthropic", "priority": 2, "weight": 1}
		]
	}`))
	handler.createProxyRule(dupPrioCtx)
	assert.Equal(t, fasthttp.StatusBadRequest, dupPrioCtx.Response.StatusCode())
	assert.Contains(t, string(dupPrioCtx.Response.Body()), "duplicate target priority: 2")

	// Valid distinct priorities create successfully
	okCtx := &fasthttp.RequestCtx{}
	okCtx.Request.SetBody([]byte(`{
		"name": "Valid Priority Targets",
		"strategy": "priority",
		"priority": 1,
		"cel_expression": "true",
		"targets": [
			{"provider": "openai", "priority": 1, "weight": 1},
			{"provider": "anthropic", "priority": 2, "weight": 1}
		]
	}`))
	handler.createProxyRule(okCtx)
	require.Equal(t, fasthttp.StatusCreated, okCtx.Response.StatusCode(), string(okCtx.Response.Body()))
	var created configstoreTables.TableProxyRule
	require.NoError(t, sonic.Unmarshal(okCtx.Response.Body(), &created))

	// Duplicate target priority on update returns 400
	updDupCtx := &fasthttp.RequestCtx{}
	updDupCtx.SetUserValue("rule_id", created.ID)
	updDupCtx.Request.SetBody([]byte(`{
		"targets": [
			{"provider": "openai", "priority": 1, "weight": 1},
			{"provider": "anthropic", "priority": 1, "weight": 1}
		]
	}`))
	handler.updateProxyRule(updDupCtx)
	assert.Equal(t, fasthttp.StatusBadRequest, updDupCtx.Response.StatusCode())
	assert.Contains(t, string(updDupCtx.Response.Body()), "duplicate target priority: 1")

	// Group adaptive duplicate model priority inside one card returns 400
	dupGroupCtx := &fasthttp.RequestCtx{}
	dupGroupCtx.Request.SetBody([]byte(`{
		"name": "Dup Group Model Prio",
		"strategy": "group_adaptive",
		"priority": 2,
		"cel_expression": "true",
		"targets": [
			{
				"provider": "openai",
				"weight": 1.0,
				"models": [
					{"model": "gpt-4o", "priority": 1},
					{"model": "gpt-4o-mini", "priority": 1}
				]
			}
		]
	}`))
	handler.createProxyRule(dupGroupCtx)
	assert.Equal(t, fasthttp.StatusBadRequest, dupGroupCtx.Response.StatusCode())
	assert.Contains(t, string(dupGroupCtx.Response.Body()), "duplicate model priority 1")

	// Group adaptive with two key-scoped cards for same provider sums cleanly to 1.0
	okGroupCtx := &fasthttp.RequestCtx{}
	okGroupCtx.Request.SetBody([]byte(`{
		"name": "Valid Group Cards",
		"strategy": "group_adaptive",
		"priority": 3,
		"cel_expression": "true",
		"targets": [
			{
				"provider": "openai",
				"key_id": "key-1",
				"weight": 0.6,
				"models": [
					{"model": "gpt-4o", "priority": 1},
					{"model": "gpt-4o-mini", "priority": 2}
				]
			},
			{
				"provider": "openai",
				"key_id": "key-2",
				"weight": 0.4,
				"models": [
					{"model": "gpt-4o", "priority": 1},
					{"model": "gpt-4o-mini", "priority": 2}
				]
			}
		]
	}`))
	handler.createProxyRule(okGroupCtx)
	require.Equal(t, fasthttp.StatusCreated, okGroupCtx.Response.StatusCode(), string(okGroupCtx.Response.Body()))
}
