package proxy

import (
	"context"
	"strings"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/plugins/routing/rules"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockRuleProvider struct {
	rules []configstoreTables.TableProxyRule
}

func (m *mockRuleProvider) GetProxyRules(ctx context.Context) ([]configstoreTables.TableProxyRule, error) {
	return m.rules, nil
}

func TestProxyEngine_SystemPromptMatch(t *testing.T) {
	proxyRules := []configstoreTables.TableProxyRule{
		{
			ID:                    "rule-1",
			Name:                  "Redirect Research to Zed",
			Enabled:               bifrost.Ptr(true),
			Priority:              10,
			CelExpression:         `system_prompt.contains("Research subagent")`,
			TargetProvider:        bifrost.Ptr("zed"),
			TargetModel:           bifrost.Ptr("gpt-5-nano"),
			TargetReasoningEffort: bifrost.Ptr("low"),
			CreatedAt:             time.Now(),
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil)
	require.NoError(t, err)
	assert.True(t, engine.HasEnabledRules())

	// Case 1: Matches system prompt
	ctx := &EvaluationContext{
		SystemPrompt: "You are Antigravity Research subagent. Help the user explore code.",
		Model:        "gemini-3.8-flash-low",
		Agent:        "antigravity",
	}

	decision, err := engine.Evaluate(context.Background(), ctx)
	require.NoError(t, err)
	require.NotNil(t, decision)
	assert.Equal(t, schemas.ModelProvider("zed"), decision.TargetProvider)
	assert.Equal(t, "gpt-5-nano", decision.TargetModel)
	assert.True(t, decision.TargetModelOverridden)
	assert.Equal(t, "low", decision.TargetReasoningEffort)
	assert.Equal(t, "rule-1", decision.MatchedRuleID)

	// Case 2: Does not match
	nonMatchCtx := &EvaluationContext{
		SystemPrompt: "You are Antigravity Coding subagent.",
		Model:        "gemini-3.8-flash-low",
		Agent:        "antigravity",
	}

	decision2, err := engine.Evaluate(context.Background(), nonMatchCtx)
	require.NoError(t, err)
	assert.Nil(t, decision2)
}

func TestProxyEngine_ModelAndAgentMatch(t *testing.T) {
	proxyRules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-fast",
			Name:           "Route Flash to Zed",
			Enabled:        bifrost.Ptr(true),
			Priority:       5,
			CelExpression:  `model.contains("flash") && agent == "agy-cli"`,
			TargetProvider: bifrost.Ptr("zed"),
			TargetModel:    bifrost.Ptr("gpt-5-nano"),
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil)
	require.NoError(t, err)

	ctx := &EvaluationContext{
		Model: "gemini-3.8-flash-high",
		Agent: "agy-cli",
	}

	decision, err := engine.Evaluate(context.Background(), ctx)
	require.NoError(t, err)
	require.NotNil(t, decision)
	assert.Equal(t, schemas.ModelProvider("zed"), decision.TargetProvider)
	assert.Equal(t, "gpt-5-nano", decision.TargetModel)
	assert.True(t, decision.TargetModelOverridden)
}

func TestProxyEngine_PriorityOrder(t *testing.T) {
	proxyRules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-p2",
			Name:           "Priority 2",
			Enabled:        bifrost.Ptr(true),
			Priority:       2,
			CelExpression:  `true`,
			TargetProvider: bifrost.Ptr("openai"),
			TargetModel:    bifrost.Ptr("gpt-4o"),
		},
		{
			ID:             "rule-p1",
			Name:           "Priority 1",
			Enabled:        bifrost.Ptr(true),
			Priority:       1,
			CelExpression:  `true`,
			TargetProvider: bifrost.Ptr("zed"),
			TargetModel:    bifrost.Ptr("gpt-5-nano"),
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil)
	require.NoError(t, err)

	decision, err := engine.Evaluate(context.Background(), &EvaluationContext{})
	require.NoError(t, err)
	require.NotNil(t, decision)
	// Even if listed in any order, priority 1 should be evaluated first
	assert.Equal(t, "rule-p1", decision.MatchedRuleID)
	assert.Equal(t, schemas.ModelProvider("zed"), decision.TargetProvider)
}

func TestProxyEngine_DisabledRuleIgnored(t *testing.T) {
	proxyRules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-disabled",
			Name:           "Disabled Rule",
			Enabled:        bifrost.Ptr(false),
			Priority:       1,
			CelExpression:  `true`,
			TargetProvider: bifrost.Ptr("zed"),
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil)
	require.NoError(t, err)
	assert.False(t, engine.HasEnabledRules())

	decision, err := engine.Evaluate(context.Background(), &EvaluationContext{})
	require.NoError(t, err)
	assert.Nil(t, decision)
}

func TestProxyEngine_MultiTargetsModelOverriddenNeedsGovernanceAndReload(t *testing.T) {
	provider := &mockRuleProvider{
		rules: []configstoreTables.TableProxyRule{
			{
				ID:              "rule-scoped",
				Name:            "Scoped Multi-Target",
				Enabled:         bifrost.Ptr(true),
				Priority:        1,
				Scope:           "virtual_key",
				ScopeID:         bifrost.Ptr("vk-1"),
				Strategy:        "weighted",
				CelExpression:   `headers["x-route"] == "multi"`,
				ParsedFallbacks: []configstoreTables.RoutingFallback{{Provider: "anthropic", Model: "claude-sonnet-4"}},
				Targets: []configstoreTables.TableProxyTarget{
					{
						ID:       "t1",
						Provider: bifrost.Ptr("antigravity"),
						Weight:   1.0,
					},
				},
			},
		},
	}

	engine, err := NewEngine(provider, nil)
	require.NoError(t, err)
	assert.True(t, engine.HasEnabledRules())
	assert.True(t, engine.NeedsGovernance())
	assert.Equal(t, 1, engine.GetRuleCount())

	bCtx := schemas.NewBifrostContext(context.Background(), time.Now().Add(time.Minute))
	bCtx.SetValue(schemas.BifrostContextKeyGovernanceVirtualKeyID, "vk-1")

	decision, err := engine.Evaluate(bCtx, &EvaluationContext{
		Model:   "gemini-3.8-flash-low",
		Headers: map[string]string{"x-route": "multi"},
	})
	require.NoError(t, err)
	require.NotNil(t, decision)
	assert.Equal(t, schemas.Antigravity, decision.TargetProvider)
	assert.Equal(t, "gemini-3.8-flash-low", decision.TargetModel)
	assert.False(t, decision.TargetModelOverridden)
	assert.Equal(t, []configstoreTables.RoutingFallback{{Provider: "anthropic", Model: "claude-sonnet-4"}}, decision.Fallbacks)

	// Reload with disabled rule updates snapshot atomically
	provider.rules[0].Enabled = bifrost.Ptr(false)
	require.NoError(t, engine.Reload(context.Background()))
	assert.False(t, engine.HasEnabledRules())
	assert.False(t, engine.NeedsGovernance())
}

func TestProxyEngine_LazyExtractionLargeBodyAndCelFields(t *testing.T) {
	largeText := strings.Repeat("a", 1<<20+64)
	largeRaw := []byte(`{"model":"gemini-3.8-flash-low","request":{"contents":[{"role":"user","parts":[{"text":"` + largeText + `"}]}]}}`)
	smallRaw := []byte(`{"model":"gemini-3.8-flash-low","request":{"systemInstruction":{"parts":[{"text":"Research subagent"}]},"contents":[{"role":"user","parts":[{"text":"hello world"}]}]},"user_agent":"antigravity/1.0"}`)

	proxyRules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-body",
			Name:           "Body check",
			Enabled:        bifrost.Ptr(true),
			Priority:       1,
			CelExpression:  `body["model"] == "gemini-3.8-flash-low" && last_user_message == "hello world" && system_prompt.contains("Research")`,
			TargetProvider: bifrost.Ptr("zed"),
			TargetModel:    bifrost.Ptr("gpt-5-nano"),
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil)
	require.NoError(t, err)

	// Small body matches body/last_user_message/system_prompt lazily
	dec1, err := engine.Evaluate(context.Background(), &EvaluationContext{
		Model:   "gemini-3.8-flash-low",
		RawBody: smallRaw,
		Headers: map[string]string{"user-agent": "antigravity/1.0"},
	})
	require.NoError(t, err)
	require.NotNil(t, dec1)
	assert.Equal(t, "rule-body", dec1.MatchedRuleID)

	// Over 1 MiB body skips full unmarshal -> body is {} -> no match (no panic/OOM)
	dec2, err := engine.Evaluate(context.Background(), &EvaluationContext{
		Model:   "gemini-3.8-flash-low",
		RawBody: largeRaw,
	})
	require.NoError(t, err)
	assert.Nil(t, dec2)
}

func TestValidateProxyCELExpression(t *testing.T) {
	// Valid boolean expressions
	assert.NoError(t, rules.ValidateProxyCELExpression(`system_prompt.contains("test")`))
	assert.NoError(t, rules.ValidateProxyCELExpression(`model == "gemini-3.8-flash-low"`))
	assert.NoError(t, rules.ValidateProxyCELExpression(`agent == "research" && headers["x-foo"] == "bar"`))
	assert.NoError(t, rules.ValidateProxyCELExpression(`body["model"] == "gemini-3.8-flash-low"`))

	// Invalid syntax
	assert.Error(t, rules.ValidateProxyCELExpression(`system_prompt.contains(`))

	// Non-boolean return type
	assert.Error(t, rules.ValidateProxyCELExpression(`system_prompt`))
	assert.Error(t, rules.ValidateProxyCELExpression(`1 + 2`))

	// Empty expression
	assert.Error(t, rules.ValidateProxyCELExpression(``))
}

func BenchmarkProxyEngine_Evaluate_ZeroRules(b *testing.B) {
	engine, err := NewEngine(&mockRuleProvider{}, nil)
	if err != nil {
		b.Fatal(err)
	}
	evalCtx := &EvaluationContext{
		Model:  "gemini-3.8-flash-low",
		Path:   "/v1internal:generateContent",
		Method: "POST",
	}
	bg := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = engine.Evaluate(bg, evalCtx)
	}
}

func BenchmarkProxyEngine_Evaluate_LazyFields(b *testing.B) {
	proxyRules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-1",
			Name:           "Model and Header Match",
			Enabled:        bifrost.Ptr(true),
			Priority:       1,
			CelExpression:  `model == "gemini-3.8-flash-low" && headers["x-mode"] == "fast"`,
			TargetProvider: bifrost.Ptr("zed"),
			TargetModel:    bifrost.Ptr("gpt-5-nano"),
		},
	}
	engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil)
	if err != nil {
		b.Fatal(err)
	}
	bCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	raw := []byte(`{"model":"gemini-3.8-flash-low","request":{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}}`)
	evalCtx := &EvaluationContext{
		Model:   "gemini-3.8-flash-low",
		Path:    "/v1internal:generateContent",
		Method:  "POST",
		Headers: map[string]string{"x-mode": "fast"},
		RawBody: raw,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = engine.Evaluate(bCtx, evalCtx)
	}
}
