package handlers

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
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
	mu             sync.RWMutex
	rules          map[string]*configstoreTables.TableCountTokenRule
	providers      map[schemas.ModelProvider]*configstoreTables.TableProvider
	getProviderErr error
}

func newMockCountTokenRuleConfigStore() *mockCountTokenRuleConfigStore {
	return &mockCountTokenRuleConfigStore{
		rules:     make(map[string]*configstoreTables.TableCountTokenRule),
		providers: make(map[schemas.ModelProvider]*configstoreTables.TableProvider),
	}
}

func (m *mockCountTokenRuleConfigStore) GetProvider(_ context.Context, provider schemas.ModelProvider) (*configstoreTables.TableProvider, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.getProviderErr != nil {
		return nil, m.getProviderErr
	}
	p, exists := m.providers[provider]
	if !exists {
		return nil, configstore.ErrNotFound
	}
	copied := *p
	return &copied, nil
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

func TestCountTokenRulesHandler_TargetProviderValidation(t *testing.T) {
	store := newMockCountTokenRuleConfigStore()
	store.providers["custom-openai-nil"] = &configstoreTables.TableProvider{
		Name: "custom-openai-nil",
		CustomProviderConfig: &schemas.CustomProviderConfig{
			BaseProviderType: schemas.OpenAI,
			AllowedRequests:  nil,
		},
	}
	store.providers["custom-bedrock-allowed"] = &configstoreTables.TableProvider{
		Name: "custom-bedrock-allowed",
		CustomProviderConfig: &schemas.CustomProviderConfig{
			BaseProviderType: schemas.Bedrock,
			AllowedRequests:  &schemas.AllowedRequests{CountTokens: true},
		},
	}
	store.providers["custom-openai-denied"] = &configstoreTables.TableProvider{
		Name: "custom-openai-denied",
		CustomProviderConfig: &schemas.CustomProviderConfig{
			BaseProviderType: schemas.OpenAI,
			AllowedRequests:  &schemas.AllowedRequests{ChatCompletion: true, CountTokens: false},
		},
	}
	store.providers["custom-antigravity"] = &configstoreTables.TableProvider{
		Name: "custom-antigravity",
		CustomProviderConfig: &schemas.CustomProviderConfig{
			BaseProviderType: schemas.Antigravity,
			AllowedRequests:  &schemas.AllowedRequests{CountTokens: true},
		},
	}

	engine, err := counttoken.NewEngine(store, nil)
	require.NoError(t, err)
	handler, err := NewCountTokenRulesHandler(store, engine, nil)
	require.NoError(t, err)

	t.Run("POST accepts all 10 supported built-in providers", func(t *testing.T) {
		supported := []string{
			"anthropic", "bedrock", "bedrock_mantle", "cohere", "deepseek",
			"gemini", "openai", "sgl", "vertex", "vllm",
		}
		for _, provider := range supported {
			ctx := &fasthttp.RequestCtx{}
			ctx.Request.SetBodyString(`{"name":"rule-` + provider + `","cel_expression":"true","target_provider":` + mustJSON(provider) + `}`)
			handler.createCountTokenRule(ctx)
			assert.Equal(t, fasthttp.StatusCreated, ctx.Response.StatusCode(), "provider=%s body=%s", provider, string(ctx.Response.Body()))
		}
	})

	t.Run("POST rejects unsupported standard providers with 400", func(t *testing.T) {
		unsupported := []string{"antigravity", "groq", "azure", "openrouter", "mistral", "fireworks"}
		for _, provider := range unsupported {
			ctx := &fasthttp.RequestCtx{}
			ctx.Request.SetBodyString(`{"name":"bad-` + provider + `","cel_expression":"true","target_provider":` + mustJSON(provider) + `}`)
			handler.createCountTokenRule(ctx)
			assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode(), "provider=%s", provider)
			assert.Contains(t, string(ctx.Response.Body()), "does not support count_tokens")
		}
	})

	t.Run("POST validates custom providers and standard custom overrides", func(t *testing.T) {
		for _, validCustom := range []string{"custom-openai-nil", "custom-bedrock-allowed"} {
			ctx := &fasthttp.RequestCtx{}
			ctx.Request.SetBodyString(`{"name":"valid-` + validCustom + `","cel_expression":"true","target_provider":` + mustJSON(validCustom) + `}`)
			handler.createCountTokenRule(ctx)
			assert.Equal(t, fasthttp.StatusCreated, ctx.Response.StatusCode(), "custom=%s body=%s", validCustom, string(ctx.Response.Body()))
		}

		for _, invalidCustom := range []string{"custom-openai-denied", "custom-antigravity", "unconfigured-custom"} {
			ctx := &fasthttp.RequestCtx{}
			ctx.Request.SetBodyString(`{"name":"invalid-` + invalidCustom + `","cel_expression":"true","target_provider":` + mustJSON(invalidCustom) + `}`)
			handler.createCountTokenRule(ctx)
			assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode(), "custom=%s", invalidCustom)
			assert.Contains(t, string(ctx.Response.Body()), "count_tokens")
		}

		// Standard provider carrying a custom override restricting count_tokens
		store.mu.Lock()
		store.providers[schemas.OpenAI] = &configstoreTables.TableProvider{
			Name: string(schemas.OpenAI),
			CustomProviderConfig: &schemas.CustomProviderConfig{
				BaseProviderType: schemas.OpenAI,
				AllowedRequests:  &schemas.AllowedRequests{ChatCompletion: true, CountTokens: false},
			},
		}
		store.mu.Unlock()
		defer func() {
			store.mu.Lock()
			delete(store.providers, schemas.OpenAI)
			store.mu.Unlock()
		}()

		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"name":"openai-overridden","cel_expression":"true","target_provider":"openai"}`)
		handler.createCountTokenRule(ctx)
		assert.Equal(t, fasthttp.StatusBadRequest, ctx.Response.StatusCode())
		assert.Contains(t, string(ctx.Response.Body()), "does not support count_tokens")
	})

	t.Run("POST returns 500 on unexpected configstore error", func(t *testing.T) {
		store.mu.Lock()
		store.getProviderErr = errors.New("db connection lost")
		store.mu.Unlock()
		defer func() {
			store.mu.Lock()
			store.getProviderErr = nil
			store.mu.Unlock()
		}()

		ctx := &fasthttp.RequestCtx{}
		ctx.Request.SetBodyString(`{"name":"db-err-rule","cel_expression":"true","target_provider":"openai"}`)
		handler.createCountTokenRule(ctx)
		assert.Equal(t, fasthttp.StatusInternalServerError, ctx.Response.StatusCode())
	})

	t.Run("PUT validates target_provider when provided and allows partial updates on legacy unsupported rules", func(t *testing.T) {
		enabled := true
		legacyID := "legacy-antigravity-rule"
		store.mu.Lock()
		store.rules[legacyID] = &configstoreTables.TableCountTokenRule{
			ID:             legacyID,
			Name:           "Legacy Antigravity",
			Enabled:        &enabled,
			Priority:       0,
			CelExpression:  "true",
			TargetProvider: "antigravity",
		}
		store.mu.Unlock()

		// Partial PUT omitting target_provider succeeds
		toggleCtx := &fasthttp.RequestCtx{}
		toggleCtx.SetUserValue("rule_id", legacyID)
		toggleCtx.Request.SetBodyString(`{"enabled":false}`)
		handler.updateCountTokenRule(toggleCtx)
		assert.Equal(t, fasthttp.StatusOK, toggleCtx.Response.StatusCode())

		// PUT supplying unsupported target_provider fails with 400
		badUpdateCtx := &fasthttp.RequestCtx{}
		badUpdateCtx.SetUserValue("rule_id", legacyID)
		badUpdateCtx.Request.SetBodyString(`{"target_provider":"groq"}`)
		handler.updateCountTokenRule(badUpdateCtx)
		assert.Equal(t, fasthttp.StatusBadRequest, badUpdateCtx.Response.StatusCode())

		// PUT supplying ineligible custom target_provider fails with 400
		badCustomCtx := &fasthttp.RequestCtx{}
		badCustomCtx.SetUserValue("rule_id", legacyID)
		badCustomCtx.Request.SetBodyString(`{"target_provider":"custom-openai-denied"}`)
		handler.updateCountTokenRule(badCustomCtx)
		assert.Equal(t, fasthttp.StatusBadRequest, badCustomCtx.Response.StatusCode())

		// PUT supplying supported built-in or eligible custom provider succeeds
		goodUpdateCtx := &fasthttp.RequestCtx{}
		goodUpdateCtx.SetUserValue("rule_id", legacyID)
		goodUpdateCtx.Request.SetBodyString(`{"target_provider":"custom-bedrock-allowed"}`)
		handler.updateCountTokenRule(goodUpdateCtx)
		assert.Equal(t, fasthttp.StatusOK, goodUpdateCtx.Response.StatusCode())
	})
}
