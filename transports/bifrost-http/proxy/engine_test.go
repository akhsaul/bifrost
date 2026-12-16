package proxy

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/kvstore"
	"github.com/maximhq/bifrost/plugins/routing"
	"github.com/maximhq/bifrost/plugins/routing/rules"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/counttoken"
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
			ID:             "rule-1",
			Name:           "Redirect Research to Zed",
			Enabled:        bifrost.Ptr(true),
			Priority:       10,
			CelExpression:  `system_prompt.contains("Research subagent")`,
			TargetProvider: bifrost.Ptr("zed"),
			TargetModel:    bifrost.Ptr("gpt-5-nano"),
			CreatedAt:      time.Now(),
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
	largeRaw := []byte(`{"model":"gemini-3.8-flash-low","request":{"systemInstruction":{"parts":[{"text":"Research subagent"}]},"contents":[{"role":"user","parts":[{"text":"` + largeText + `"}]},{"role":"user","parts":[{"text":"hello world"}]}]}}`)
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

	// Over 1 MiB body (e.g. 500K/1M context sessions) is also evaluated without size rejection
	dec2, err := engine.Evaluate(context.Background(), &EvaluationContext{
		Model:   "gemini-3.8-flash-low",
		RawBody: largeRaw,
	})
	require.NoError(t, err)
	require.NotNil(t, dec2)
	assert.Equal(t, "rule-body", dec2.MatchedRuleID)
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

type mockCountTokenRuleProvider struct {
	rules []configstoreTables.TableCountTokenRule
}

func (m *mockCountTokenRuleProvider) GetCountTokenRules(_ context.Context) ([]configstoreTables.TableCountTokenRule, error) {
	return m.rules, nil
}

func newProxyRoutingPlugin(t *testing.T, ctRules []configstoreTables.TableCountTokenRule) (*routing.RoutingPlugin, schemas.KVStore) {
	t.Helper()
	kv, err := kvstore.New(kvstore.Config{CleanupInterval: time.Hour})
	require.NoError(t, err)
	ruleStore, err := rules.NewLocalStore(context.Background(), noopLogger{}, nil)
	require.NoError(t, err)
	rp, err := routing.InitFromStore(context.Background(), &routing.Config{KVStore: kv}, noopLogger{}, nil, ruleStore, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rp.Cleanup() })

	if len(ctRules) > 0 {
		ctEngine, err := counttoken.NewEngine(&mockCountTokenRuleProvider{rules: ctRules}, noopLogger{})
		require.NoError(t, err)
		rp.SetCountTokenRuleResolver(func(_ *schemas.BifrostContext, provider schemas.ModelProvider, model string, headers map[string]string) *routing.CountTokenRuleDecision {
			d := ctEngine.Evaluate(&counttoken.EvaluationContext{
				Model:    model,
				Provider: string(provider),
				Headers:  headers,
			})
			if d == nil {
				return nil
			}
			targetProvider := schemas.ModelProvider(strings.TrimSpace(d.TargetProvider))
			rawModel := strings.TrimSpace(d.TargetModel)
			if rawModel == "" {
				rawModel = model
			}
			return &routing.CountTokenRuleDecision{
				RuleID:         d.RuleID,
				RuleName:       d.RuleName,
				TargetProvider: targetProvider,
				TargetModel:    counttoken.NormalizeModelForProvider(nil, targetProvider, rawModel),
				TargetKeyID:    strings.TrimSpace(d.TargetKeyID),
			}
		})
	}
	return rp, kv
}

func TestProxyEngine_TotalTokensWithCountTokenRulesAndTurn2(t *testing.T) {
	t.Run("Turn-1 Proxy Rule uses Count Token Rule with header matching, key pin, and ProxyRule logs", func(t *testing.T) {
		rp, _ := newProxyRoutingPlugin(t, []configstoreTables.TableCountTokenRule{
			{
				ID:             "ct-proxy-1",
				Name:           "Proxy Count Rule",
				Enabled:        bifrost.Ptr(true),
				Priority:       1,
				CelExpression:  `model == "bifrost-test" && headers["x-client"] == "agy"`,
				TargetProvider: "gemini",
				TargetModel:    bifrost.Ptr("gemini-2.5-flash"),
				TargetKeyID:    bifrost.Ptr("gem-key-7"),
			},
		})

		var countCalls atomic.Int32
		var seenProv schemas.ModelProvider
		var seenModel string
		var seenKeyID string
		rp.SetCountTokensRequestExecutor(func(cCtx *schemas.BifrostContext, cReq *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			seenProv = cReq.Provider
			seenModel = cReq.Model
			seenKeyID, _ = cCtx.Value(schemas.BifrostContextKeyAPIKeyID).(string)
			return &schemas.BifrostCountTokensResponse{InputTokens: 1000}, nil
		})

		proxyRules := []configstoreTables.TableProxyRule{
			{
				ID:             "proxy-tok-1",
				Name:           "Large Proxy Request",
				Enabled:        bifrost.Ptr(true),
				Priority:       1,
				CelExpression:  `model == "bifrost-test" && total_tokens >= 1000`,
				TargetProvider: bifrost.Ptr("zed"),
				TargetModel:    bifrost.Ptr("gpt-5-nano"),
			},
		}

		engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil, WithRoutingPluginResolver(func() *routing.RoutingPlugin { return rp }))
		require.NoError(t, err)

		bCtx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer bCtx.Cancel()
		bCtx.SetValue(schemas.BifrostContextKeySessionID, "proxy-sess-1")

		// Deliberately pass mixed-case header without pre-populating BifrostContextKeyRequestHeaders.
		rawBody := []byte(`{"model":"bifrost-test","request":{"contents":[{"role":"user","parts":[{"text":"hello proxy"}]}]}}`)
		decision, err := engine.Evaluate(bCtx, &EvaluationContext{
			Model:   "bifrost-test",
			Headers: map[string]string{"X-Client": "agy"},
			RawBody: rawBody,
		})
		require.NoError(t, err)
		require.NotNil(t, decision)
		require.Equal(t, int32(1), countCalls.Load())
		require.Equal(t, schemas.Gemini, seenProv)
		require.Equal(t, "gemini-2.5-flash", seenModel)
		require.Equal(t, "gem-key-7", seenKeyID)
		require.Equal(t, schemas.ModelProvider("zed"), decision.TargetProvider)
		require.Equal(t, "gpt-5-nano", decision.TargetModel)

		var sawProxyEngineLog bool
		for _, entry := range bCtx.GetRoutingEngineLogs() {
			if entry.Engine == schemas.RoutingEngineProxyRule && strings.Contains(entry.Message, "Proxy Count Rule") {
				sawProxyEngineLog = true
			}
		}
		require.True(t, sawProxyEngineLog)

		// Turn 2 in same session: trailing user message -> 1000 + 100 = 1100, zero external calls.
		bCtx2 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer bCtx2.Cancel()
		bCtx2.SetValue(schemas.BifrostContextKeySessionID, "proxy-sess-1")
		rawTurn2 := []byte(`{"model":"bifrost-test","request":{"contents":[{"role":"user","parts":[{"text":"hello proxy"}]},{"role":"model","parts":[{"text":"ok"}]},{"role":"user","parts":[{"text":"follow up"}]}]}}`)
		decision2, err := engine.Evaluate(bCtx2, &EvaluationContext{
			Model:   "bifrost-test",
			Headers: map[string]string{"X-Client": "agy"},
			RawBody: rawTurn2,
		})
		require.NoError(t, err)
		require.NotNil(t, decision2)
		require.Equal(t, int32(1), countCalls.Load())

		// Turn 3 in same session: trailing functionResponse (normalized to function_call_output) of 400 chars -> 1100 + 100 = 1200, zero external calls.
		bCtx3 := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
		defer bCtx3.Cancel()
		bCtx3.SetValue(schemas.BifrostContextKeySessionID, "proxy-sess-1")
		payload400 := strings.Repeat("z", 390) // plus JSON wrapping around {"result":"..."} >= 400 chars; verify >= 1200 and 0 external calls
		rawTurn3 := []byte(`{"model":"bifrost-test","request":{"contents":[{"role":"user","parts":[{"functionResponse":{"name":"fn","response":{"result":"` + payload400 + `"}}}]}]}}`)
		decision3, err := engine.Evaluate(bCtx3, &EvaluationContext{
			Model:   "bifrost-test",
			Headers: map[string]string{"X-Client": "agy"},
			RawBody: rawTurn3,
		})
		require.NoError(t, err)
		require.NotNil(t, decision3)
		require.Equal(t, int32(1), countCalls.Load())
		var sawTurn3Est bool
		for _, entry := range bCtx3.GetRoutingEngineLogs() {
			if entry.Engine == schemas.RoutingEngineProxyRule && strings.Contains(entry.Message, "non_user_chars_div_4") {
				sawTurn3Est = true
			}
		}
		require.True(t, sawTurn3Est)
	})

	t.Run("Proxy Rule lazy short-circuit and once-per-pass ComputeTotalTokens", func(t *testing.T) {
		rp, _ := newProxyRoutingPlugin(t, []configstoreTables.TableCountTokenRule{
			{
				ID:             "ct-p-lazy",
				Name:           "Lazy CT",
				Enabled:        bifrost.Ptr(true),
				Priority:       1,
				CelExpression:  `true`,
				TargetProvider: "gemini",
				TargetModel:    bifrost.Ptr("gemini-2.5-flash"),
			},
		})
		var countCalls atomic.Int32
		rp.SetCountTokensRequestExecutor(func(_ *schemas.BifrostContext, _ *schemas.BifrostResponsesRequest) (*schemas.BifrostCountTokensResponse, *schemas.BifrostError) {
			countCalls.Add(1)
			return &schemas.BifrostCountTokensResponse{InputTokens: 250}, nil
		})

		proxyRules := []configstoreTables.TableProxyRule{
			{
				ID:             "p-fast",
				Name:           "Fast First",
				Enabled:        bifrost.Ptr(true),
				Priority:       1,
				CelExpression:  `model == "fast-proxy"`,
				TargetProvider: bifrost.Ptr("zed"),
				TargetModel:    bifrost.Ptr("gpt-5-nano"),
			},
			{
				ID:             "p-sc",
				Name:           "Short Circuit Tokens",
				Enabled:        bifrost.Ptr(true),
				Priority:       2,
				CelExpression:  `model == "other-proxy" && total_tokens > 0`,
				TargetProvider: bifrost.Ptr("zed"),
				TargetModel:    bifrost.Ptr("gpt-5-nano"),
			},
			{
				ID:             "p-chain-1",
				Name:           "Chain Tokens 1",
				Enabled:        bifrost.Ptr(true),
				Priority:       3,
				ChainRule:      true,
				CelExpression:  `total_tokens > 100`,
				TargetProvider: bifrost.Ptr("antigravity"),
				TargetModel:    bifrost.Ptr("step-1"),
			},
			{
				ID:             "p-chain-2",
				Name:           "Chain Tokens 2",
				Enabled:        bifrost.Ptr(true),
				Priority:       4,
				CelExpression:  `total_tokens < 500`,
				TargetProvider: bifrost.Ptr("zed"),
				TargetModel:    bifrost.Ptr("gpt-5-mini"),
			},
		}

		engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil, WithRoutingPluginResolver(func() *routing.RoutingPlugin { return rp }))
		require.NoError(t, err)

		raw := []byte(`{"model":"x","request":{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}}`)

		// 1. Matches p-fast -> 0 count calls
		dec1, err := engine.Evaluate(context.Background(), &EvaluationContext{Model: "fast-proxy", RawBody: raw})
		require.NoError(t, err)
		require.NotNil(t, dec1)
		require.Equal(t, int32(0), countCalls.Load())

		// 2. Skips p-fast, short-circuits p-sc? No, hits p-chain-1 and p-chain-2 -> exactly 1 count call total!
		dec2, err := engine.Evaluate(context.Background(), &EvaluationContext{Model: "bifrost-test", RawBody: raw})
		require.NoError(t, err)
		require.NotNil(t, dec2)
		require.Equal(t, "p-chain-2", dec2.MatchedRuleID)
		require.Equal(t, int32(1), countCalls.Load())
	})
}

func TestProxyEngine_PriorityStrategyTargetFallbacksAndExplicitFallbacks(t *testing.T) {
	p1, p2, p3 := 1, 2, 3
	proxyRules := []configstoreTables.TableProxyRule{
		{
			ID:            "rule-priority-targets",
			Name:          "Antigravity Priority Targets",
			Enabled:       bifrost.Ptr(true),
			Priority:      1,
			Strategy:      "priority",
			CelExpression: `true`,
			Targets: []configstoreTables.TableProxyTarget{
				{ID: "t3", Provider: bifrost.Ptr("antigravity"), KeyID: bifrost.Ptr("key-3"), Priority: &p3, Weight: 1},
				{ID: "t1", Provider: bifrost.Ptr("antigravity"), KeyID: bifrost.Ptr("key-1"), Priority: &p1, Weight: 1},
				{ID: "t2", Provider: bifrost.Ptr("antigravity"), KeyID: bifrost.Ptr("key-2"), Priority: &p2, Weight: 1},
			},
			ParsedFallbacks: []configstoreTables.RoutingFallback{
				{Fallback: schemas.Fallback{Provider: "antigravity"}},
			},
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil)
	require.NoError(t, err)

	decision, err := engine.Evaluate(context.Background(), &EvaluationContext{
		Model: "gemini-2.5-flash",
	})
	require.NoError(t, err)
	require.NotNil(t, decision)
	assert.Equal(t, schemas.Antigravity, decision.TargetProvider)
	assert.Equal(t, "gemini-2.5-flash", decision.TargetModel)
	assert.Equal(t, "key-1", decision.TargetKeyID)
	assert.Equal(t, []configstoreTables.RoutingFallback{
		{Fallback: schemas.Fallback{Provider: "antigravity", KeyID: "key-2"}},
		{Fallback: schemas.Fallback{Provider: "antigravity", KeyID: "key-3"}},
		{Fallback: schemas.Fallback{Provider: "antigravity"}},
	}, decision.Fallbacks)

	// Model-less fallbacks inherit FallbackModel (the model entering the matched rule step)
	// or fall back to TargetModel when not overridden before clientModel.
	decision.FallbackModel = ""
	decision.TargetModel = "gemini-4-hydrogen-low"
	resolvedFallbacks := decision.ResolveFallbacks("gemini-4-neon-medium")
	assert.Equal(t, []schemas.Fallback{
		{Provider: "antigravity", Model: "gemini-4-hydrogen-low", KeyID: "key-2"},
		{Provider: "antigravity", Model: "gemini-4-hydrogen-low", KeyID: "key-3"},
		{Provider: "antigravity", Model: "gemini-4-hydrogen-low"},
	}, resolvedFallbacks)
}

func TestProxyEngine_ModelLessFallbacksPreserveStepModelNotTargetOverride(t *testing.T) {
	p1, p2, p3 := 1, 2, 3
	proxyRules := []configstoreTables.TableProxyRule{
		{
			ID:            "rule-chain-commit",
			Name:          "agy-cli for git commit",
			Enabled:       bifrost.Ptr(true),
			Priority:      1,
			ChainRule:     true,
			CelExpression: `model == "gemini-4-neon-medium" && headers["x-chain"] == "commit"`,
			Targets: []configstoreTables.TableProxyTarget{
				{ID: "tc1", Model: bifrost.Ptr("gemini-4-hydrogen-low"), Weight: 1},
			},
		},
		{
			ID:            "rule-hydrogen",
			Name:          "agy-cli for hydrogen",
			Enabled:       bifrost.Ptr(true),
			Priority:      2,
			Strategy:      "priority",
			CelExpression: `model.contains("gemini-4-hydrogen")`,
			Targets: []configstoreTables.TableProxyTarget{
				{ID: "th1", Provider: bifrost.Ptr("gemini-web"), Model: bifrost.Ptr("gemini-4-hydrogen"), KeyID: bifrost.Ptr("gw-1"), Priority: &p1, Weight: 1},
				{ID: "th2", Provider: bifrost.Ptr("antigravity"), KeyID: bifrost.Ptr("ag-1"), Priority: &p2, Weight: 1},
			},
			ParsedFallbacks: []configstoreTables.RoutingFallback{
				{Fallback: schemas.Fallback{Provider: "antigravity"}},
			},
		},
		{
			ID:            "rule-neon",
			Name:          "agy-cli for neon",
			Enabled:       bifrost.Ptr(true),
			Priority:      3,
			Strategy:      "priority",
			CelExpression: `model.contains("gemini-4-neon")`,
			Targets: []configstoreTables.TableProxyTarget{
				{ID: "tn1", Provider: bifrost.Ptr("gemini-web"), Model: bifrost.Ptr("gemini-4-neon"), KeyID: bifrost.Ptr("gw-1"), Priority: &p1, Weight: 1},
				{ID: "tn2", Provider: bifrost.Ptr("gemini-web"), Model: bifrost.Ptr("gemini-4-neon"), KeyID: bifrost.Ptr("gw-2"), Priority: &p2, Weight: 1},
				{ID: "tn3", Provider: bifrost.Ptr("antigravity"), KeyID: bifrost.Ptr("ag-1"), Priority: &p3, Weight: 1},
			},
			ParsedFallbacks: []configstoreTables.RoutingFallback{
				{Fallback: schemas.Fallback{Provider: "antigravity"}},
			},
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: proxyRules}, nil)
	require.NoError(t, err)

	// 1. Direct match on rule-neon: gemini-web overrides model to gemini-4-neon,
	// while model-less antigravity fallbacks must keep clientModel (gemini-4-neon-medium).
	decNeon, err := engine.Evaluate(context.Background(), &EvaluationContext{
		Model: "gemini-4-neon-medium",
	})
	require.NoError(t, err)
	require.NotNil(t, decNeon)
	assert.Equal(t, schemas.ModelProvider("gemini-web"), decNeon.TargetProvider)
	assert.Equal(t, "gemini-4-neon", decNeon.TargetModel)
	assert.Equal(t, "gemini-4-neon-medium", decNeon.FallbackModel)
	assert.Equal(t, []schemas.Fallback{
		{Provider: "gemini-web", Model: "gemini-4-neon", KeyID: "gw-2"},
		{Provider: "antigravity", Model: "gemini-4-neon-medium", KeyID: "ag-1"},
		{Provider: "antigravity", Model: "gemini-4-neon-medium"},
	}, decNeon.ResolveFallbacks("gemini-4-neon-medium"))

	// 2. Chained match: rule-chain-commit rewrites model to gemini-4-hydrogen-low,
	// then rule-hydrogen picks gemini-web/gemini-4-hydrogen; model-less antigravity
	// fallbacks must inherit gemini-4-hydrogen-low (step model), not gemini-4-hydrogen.
	decChain, err := engine.Evaluate(context.Background(), &EvaluationContext{
		Model:   "gemini-4-neon-medium",
		Headers: map[string]string{"x-chain": "commit"},
	})
	require.NoError(t, err)
	require.NotNil(t, decChain)
	assert.Equal(t, schemas.ModelProvider("gemini-web"), decChain.TargetProvider)
	assert.Equal(t, "gemini-4-hydrogen", decChain.TargetModel)
	assert.Equal(t, "gemini-4-hydrogen-low", decChain.FallbackModel)
	assert.Equal(t, []schemas.Fallback{
		{Provider: "antigravity", Model: "gemini-4-hydrogen-low", KeyID: "ag-1"},
		{Provider: "antigravity", Model: "gemini-4-hydrogen-low"},
	}, decChain.ResolveFallbacks("gemini-4-neon-medium"))
}
