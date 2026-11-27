package handlers

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/counttoken"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
	"gorm.io/gorm"
)

type mockCountTokenRuleConfigStore struct {
	configstore.ConfigStore
	mu    sync.RWMutex
	rules map[string]*configstoreTables.TableCountTokenRule
}

func newMockCountTokenRuleConfigStore() *mockCountTokenRuleConfigStore {
	return &mockCountTokenRuleConfigStore{
		rules: make(map[string]*configstoreTables.TableCountTokenRule),
	}
}

func (m *mockCountTokenRuleConfigStore) GetCountTokenRules(_ context.Context) ([]configstoreTables.TableCountTokenRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	result := make([]configstoreTables.TableCountTokenRule, 0, len(m.rules))
	for _, r := range m.rules {
		result = append(result, *r)
	}
	return result, nil
}

func (m *mockCountTokenRuleConfigStore) GetCountTokenRule(_ context.Context, id string) (*configstoreTables.TableCountTokenRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rule, exists := m.rules[id]
	if !exists {
		return nil, configstore.ErrNotFound
	}
	copied := *rule
	return &copied, nil
}

func (m *mockCountTokenRuleConfigStore) CreateCountTokenRule(_ context.Context, rule *configstoreTables.TableCountTokenRule, _ ...*gorm.DB) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, existing := range m.rules {
		if existing.Name == rule.Name {
			return configstore.ErrAlreadyExists
		}
	}
	rule.CreatedAt = time.Now()
	rule.UpdatedAt = time.Now()
	copied := *rule
	m.rules[rule.ID] = &copied
	return nil
}

func (m *mockCountTokenRuleConfigStore) UpdateCountTokenRule(_ context.Context, rule *configstoreTables.TableCountTokenRule, _ ...*gorm.DB) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.rules[rule.ID]; !exists {
		return configstore.ErrNotFound
	}
	rule.UpdatedAt = time.Now()
	copied := *rule
	m.rules[rule.ID] = &copied
	return nil
}

func (m *mockCountTokenRuleConfigStore) DeleteCountTokenRule(_ context.Context, id string, _ ...*gorm.DB) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.rules[id]; !exists {
		return configstore.ErrNotFound
	}
	delete(m.rules, id)
	return nil
}

func TestCountTokenRulesHandler_CRUDAndEngineReload(t *testing.T) {
	store := newMockCountTokenRuleConfigStore()
	engine, err := counttoken.NewEngine(store, nil)
	require.NoError(t, err)
	assert.False(t, engine.HasRules())

	handler, err := NewCountTokenRulesHandler(store, engine, nil)
	require.NoError(t, err)

	var createdID string

	t.Run("Create valid rule reloads engine", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{
			"name": "Supermemory Fast Alias",
			"description": "Route alias to Gemini",
			"priority": 1,
			"cel_expression": "model == \"supermemory-fast\"",
			"query": {"combinator": "and", "rules": [{"field": "model", "operator": "=", "value": "supermemory-fast"}]},
			"target_provider": "gemini",
			"target_model": "gemini-2.5-flash",
			"target_key_id": "gem-key-1"
		}`)

		handler.createCountTokenRule(ctx)
		assert.Equal(t, fasthttp.StatusCreated, ctx.Response.StatusCode())

		var created configstoreTables.TableCountTokenRule
		require.NoError(t, sonic.Unmarshal(ctx.Response.Body(), &created))
		createdID = created.ID
		assert.NotEmpty(t, createdID)
		assert.Equal(t, "gemini", created.TargetProvider)
		require.NotNil(t, created.TargetModel)
		assert.Equal(t, "gemini-2.5-flash", *created.TargetModel)
		require.NotNil(t, created.TargetKeyID)
		assert.Equal(t, "gem-key-1", *created.TargetKeyID)

		// Engine snapshot must now contain the rule immediately
		assert.True(t, engine.HasRules())
		decision := engine.Evaluate(&counttoken.EvaluationContext{Model: "supermemory-fast"})
		require.NotNil(t, decision)
		assert.Equal(t, "gemini", decision.TargetProvider)
		assert.Equal(t, "gemini-2.5-flash", decision.TargetModel)
		assert.Equal(t, "gem-key-1", decision.TargetKeyID)
	})

	t.Run("Reject duplicate rule name with 409", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{
			"name": "Supermemory Fast Alias",
			"cel_expression": "true",
			"target_provider": "openai"
		}`)
		handler.createCountTokenRule(ctx)
		assert.Equal(t, fasthttp.StatusConflict, ctx.Response.StatusCode())
	})

	t.Run("Reject disallowed CEL variables", func(t *testing.T) {
		for _, expr := range []string{
			`budget_used > 10.0`,
			`request_type == "count_tokens"`,
			`params["region"] == "us"`,
			`model`,
		} {
			ctx := &fasthttp.RequestCtx{}
			ctx.Request.SetBodyString(`{"name":"Bad CEL","cel_expression":` + mustJSON(expr) + `,"target_provider":"openai"}`)
			handler.createCountTokenRule(ctx)
			assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode(), "expr=%s", expr)
			assert.True(t, strings.Contains(string(ctx.Response.Body()), "invalid CEL expression"))
		}
	})

	t.Run("Reject missing required fields", func(t *testing.T) {
		ctx1 := &fasthttp.RequestCtx{}
		ctx1.Request.SetBodyString(`{"cel_expression":"true","target_provider":"openai"}`)
		handler.createCountTokenRule(ctx1)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx1.Response.StatusCode())

		ctx2 := &fasthttp.RequestCtx{}
		ctx2.Request.SetBodyString(`{"name":"Missing Target","cel_expression":"true"}`)
		handler.createCountTokenRule(ctx2)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx2.Response.StatusCode())
	})

	t.Run("Update clears optional target_model, target_key_id, and query", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.SetUserValue("rule_id", createdID)
		ctx.Request.SetBodyString(`{
			"cel_expression": "headers[\"X-Client\"] == \"gomemory\"",
			"clear_query": true,
			"target_provider": "anthropic",
			"target_model": "",
			"target_key_id": ""
		}`)

		handler.updateCountTokenRule(ctx)
		assert.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())

		var updated configstoreTables.TableCountTokenRule
		require.NoError(t, sonic.Unmarshal(ctx.Response.Body(), &updated))
		assert.Equal(t, "anthropic", updated.TargetProvider)
		assert.Nil(t, updated.TargetModel)
		assert.Nil(t, updated.TargetKeyID)
		assert.Nil(t, updated.ParsedQuery)

		decision := engine.Evaluate(&counttoken.EvaluationContext{
			Model:   "claude-sonnet-4-5",
			Headers: map[string]string{"x-client": "gomemory"},
		})
		require.NotNil(t, decision)
		assert.Equal(t, "anthropic", decision.TargetProvider)
		assert.Empty(t, decision.TargetModel)
		assert.Empty(t, decision.TargetKeyID)
	})

	t.Run("Delete reloads engine", func(t *testing.T) {
		ctx := &fasthttp.RequestCtx{}
		ctx.SetUserValue("rule_id", createdID)
		handler.deleteCountTokenRule(ctx)
		assert.Equal(t, fasthttp.StatusOK, ctx.Response.StatusCode())
		assert.False(t, engine.HasRules())

		getCtx := &fasthttp.RequestCtx{}
		getCtx.SetUserValue("rule_id", createdID)
		handler.getCountTokenRule(getCtx)
		assert.Equal(t, fasthttp.StatusNotFound, getCtx.Response.StatusCode())
	})
}

func mustJSON(s string) string {
	b, _ := sonic.Marshal(s)
	return string(b)
}
