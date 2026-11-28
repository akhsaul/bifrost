package counttoken

import (
	"context"
	"sync"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockRuleProvider struct {
	mu    sync.RWMutex
	rules []configstoreTables.TableCountTokenRule
}

func (m *mockRuleProvider) GetCountTokenRules(_ context.Context) ([]configstoreTables.TableCountTokenRule, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]configstoreTables.TableCountTokenRule, len(m.rules))
	copy(out, m.rules)
	return out, nil
}

func (m *mockRuleProvider) setRules(rules []configstoreTables.TableCountTokenRule) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules = rules
}

func TestValidateCELExpression(t *testing.T) {
	validExprs := []string{
		`model == "supermemory-fast"`,
		`provider == "" && model.startsWith("supermemory-")`,
		`headers["X-Client"] == "gomemory"`,
		`"x-custom" in headers && provider in ["openai", "anthropic"]`,
		`true`,
	}
	for _, expr := range validExprs {
		assert.NoError(t, ValidateCELExpression(expr), "expected valid CEL: %s", expr)
	}

	invalidExprs := []string{
		"",
		"   ",
		"model",
		`request_type == "count_tokens"`,
		`budget_used > 50.0`,
		`params["region"] == "us"`,
		`complexity_tier == "SIMPLE"`,
		`system_prompt.contains("abc")`,
		`model ==`,
	}
	for _, expr := range invalidExprs {
		assert.Error(t, ValidateCELExpression(expr), "expected invalid CEL: %q", expr)
	}
}

func TestEngine_EvaluateAndReload(t *testing.T) {
	now := time.Now().UTC()
	provider := &mockRuleProvider{
		rules: []configstoreTables.TableCountTokenRule{
			{
				ID:             "rule-disabled",
				Name:           "Disabled High Prio",
				Enabled:        bifrost.Ptr(false),
				Priority:       0,
				CelExpression:  `true`,
				TargetProvider: "openai",
				CreatedAt:      now,
			},
			{
				ID:             "rule-low-prio",
				Name:           "Fallback Fast Rule",
				Enabled:        bifrost.Ptr(true),
				Priority:       20,
				CelExpression:  `model == "supermemory-fast"`,
				TargetProvider: "openai",
				TargetModel:    bifrost.Ptr("gpt-4o-mini"),
				CreatedAt:      now,
			},
			{
				ID:             "rule-high-prio",
				Name:           "Header Override Rule",
				Enabled:        bifrost.Ptr(true),
				Priority:       5,
				CelExpression:  `headers["X-Client"] == "gomemory" && model == "supermemory-fast"`,
				TargetProvider: "gemini",
				TargetModel:    bifrost.Ptr("gemini-2.5-flash"),
				TargetKeyID:    bifrost.Ptr("gem-key-1"),
				CreatedAt:      now,
			},
		},
	}

	engine, err := NewEngine(provider, nil)
	require.NoError(t, err)
	assert.True(t, engine.HasRules())

	// Matches higher-priority header+model rule (case-insensitive header lookup)
	decision := engine.Evaluate(&EvaluationContext{
		Model:    "supermemory-fast",
		Provider: "",
		Headers:  map[string]string{"X-Client": "gomemory"},
	})
	require.NotNil(t, decision)
	assert.Equal(t, "rule-high-prio", decision.RuleID)
	assert.Equal(t, "gemini", decision.TargetProvider)
	assert.Equal(t, "gemini-2.5-flash", decision.TargetModel)
	assert.Equal(t, "gem-key-1", decision.TargetKeyID)

	// Missing header in rule-high-prio should gracefully fall through to rule-low-prio
	decision2 := engine.Evaluate(&EvaluationContext{
		Model:    "supermemory-fast",
		Provider: "",
	})
	require.NotNil(t, decision2)
	assert.Equal(t, "rule-low-prio", decision2.RuleID)
	assert.Equal(t, "openai", decision2.TargetProvider)
	assert.Equal(t, "gpt-4o-mini", decision2.TargetModel)
	assert.Empty(t, decision2.TargetKeyID)

	// No match
	assert.Nil(t, engine.Evaluate(&EvaluationContext{Model: "gpt-4o", Provider: "openai"}))

	// Live reload removes rules -> HasRules becomes false
	provider.setRules(nil)
	require.NoError(t, engine.Reload(context.Background()))
	assert.False(t, engine.HasRules())
	assert.Nil(t, engine.Evaluate(&EvaluationContext{Model: "supermemory-fast"}))
}

func BenchmarkEngineEvaluate_NoRules(b *testing.B) {
	engine, err := NewEngine(&mockRuleProvider{}, nil)
	require.NoError(b, err)

	b.ReportAllocs()
	for b.Loop() {
		if engine.HasRules() {
			b.Fatal("expected no rules")
		}
	}
}

func BenchmarkEngineEvaluate_MatchingRule(b *testing.B) {
	provider := &mockRuleProvider{
		rules: []configstoreTables.TableCountTokenRule{
			{
				ID:             "rule-1",
				Name:           "Alias Fast",
				Enabled:        bifrost.Ptr(true),
				Priority:       1,
				CelExpression:  `model == "supermemory-fast"`,
				TargetProvider: "gemini",
				TargetModel:    bifrost.Ptr("gemini-2.5-flash"),
			},
		},
	}
	engine, err := NewEngine(provider, nil)
	require.NoError(b, err)

	evalCtx := &EvaluationContext{
		Model:    "supermemory-fast",
		Provider: "",
		Headers:  map[string]string{"x-client": "gomemory"},
	}

	b.ReportAllocs()
	for b.Loop() {
		d := engine.Evaluate(evalCtx)
		if d == nil {
			b.Fatal("expected decision")
		}
	}
}

func TestNormalizeModelForProvider(t *testing.T) {
	cfg := &lib.Config{
		Providers: map[schemas.ModelProvider]configstore.ProviderConfig{
			schemas.Gemini: {
				Keys: []schemas.Key{
					{
						ID:                "k1",
						Models:            schemas.WhiteList{"gemini-3.8-flash", "gemini-2.5-pro"},
						BlacklistedModels: schemas.BlackList{"gemini-2.5-pro"},
					},
					{
						ID:     "k2",
						Models: schemas.WhiteList{"gemini-2.5-flash"},
					},
				},
			},
			schemas.OpenAI: {
				Keys: []schemas.Key{
					{
						ID:     "o1",
						Models: schemas.WhiteList{"gpt-4o-mini"},
					},
				},
			},
		},
	}

	assert.Equal(t, "", NormalizeModelForProvider(cfg, schemas.Gemini, "   "))
	assert.Equal(t, "gpt-4o-mini", NormalizeModelForProvider(cfg, schemas.OpenAI, "openai/gpt-4o-mini"))
	assert.Equal(t, "gemini-3.8-flash", NormalizeModelForProvider(cfg, schemas.Gemini, "gemini/gemini-3.8-flash"))
	assert.Equal(t, "gemini-3.8-flash", NormalizeModelForProvider(cfg, schemas.Gemini, "models/gemini-3-8-flash"))
	assert.Equal(t, "gemini-3.8-flash", NormalizeModelForProvider(cfg, schemas.Gemini, "google/gemini-3.8-flash"))
	assert.Equal(t, "gemini-2.5-flash", NormalizeModelForProvider(cfg, schemas.Gemini, "gemini-2-5-flash"))
	// Blacklisted model on k1 should not be matched as allowed; returns trimmed/normalized input if no non-blacklisted key allows it.
	assert.Equal(t, "gemini-2-5-pro", NormalizeModelForProvider(cfg, schemas.Gemini, "gemini-2-5-pro"))
	// Nil config still strips provider and Gemini prefixes cleanly.
	assert.Equal(t, "gemini-3.8-flash", NormalizeModelForProvider(nil, schemas.Gemini, "google/models/gemini-3.8-flash"))
	assert.Equal(t, "gemini-3.8-flash", NormalizeModelForProvider(nil, schemas.Gemini, "models/gemini-3.8-flash"))
	assert.Equal(t, "claude-sonnet-4-5", NormalizeModelForProvider(nil, schemas.Anthropic, "anthropic/claude-sonnet-4-5"))
}
