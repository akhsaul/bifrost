package handlers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
	"gorm.io/gorm"
)

type mockProxyConfigStore struct {
	configstore.ConfigStore
	rules map[string]*configstoreTables.TableProxyRule
}

func newMockProxyConfigStore() *mockProxyConfigStore {
	return &mockProxyConfigStore{
		rules: make(map[string]*configstoreTables.TableProxyRule),
	}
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
	rule.CreatedAt = time.Now()
	rule.UpdatedAt = time.Now()
	copied := *rule
	m.rules[rule.ID] = &copied
	return nil
}

func (m *mockProxyConfigStore) UpdateProxyRule(ctx context.Context, rule *configstoreTables.TableProxyRule, tx ...*gorm.DB) error {
	if _, exists := m.rules[rule.ID]; !exists {
		return configstore.ErrNotFound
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

func TestProxyHandler_CRUD(t *testing.T) {
	store := newMockProxyConfigStore()
	handler, err := NewProxyHandler(store, nil)
	require.NoError(t, err)
	require.NotNil(t, handler)

	// 1. Create a valid proxy rule
	t.Run("Create valid rule", func(t *testing.T) {
		reqBody := `{
			"name": "Route Research Agent to Zed",
			"description": "Forward research agent chat to gpt-5-nano",
			"cel_expression": "system_prompt.contains(\"Research subagent\")",
			"target_provider": "zed",
			"target_model": "gpt-5-nano",
			"target_reasoning_effort": "low",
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
		assert.Equal(t, "zed", created.TargetProvider)
		assert.Equal(t, "gpt-5-nano", *created.TargetModel)
		assert.Equal(t, "low", *created.TargetReasoningEffort)
		assert.Equal(t, 1, created.Priority)
		assert.True(t, created.EnabledValue())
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
