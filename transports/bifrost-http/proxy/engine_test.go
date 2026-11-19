package proxy

import (
	"context"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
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
	rules := []configstoreTables.TableProxyRule{
		{
			ID:                    "rule-1",
			Name:                  "Redirect Research to Zed",
			Enabled:               bifrost.Ptr(true),
			Priority:              10,
			CelExpression:         `system_prompt.contains("Research subagent")`,
			TargetProvider:        "zed",
			TargetModel:           bifrost.Ptr("gpt-5-nano"),
			TargetReasoningEffort: bifrost.Ptr("low"),
			CreatedAt:             time.Now(),
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: rules}, nil)
	require.NoError(t, err)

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
	rules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-fast",
			Name:           "Route Flash to Zed",
			Enabled:        bifrost.Ptr(true),
			Priority:       5,
			CelExpression:  `model.contains("flash") && agent == "agy-cli"`,
			TargetProvider: "zed",
			TargetModel:    bifrost.Ptr("gpt-5-nano"),
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: rules}, nil)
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
}

func TestProxyEngine_PriorityOrder(t *testing.T) {
	rules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-p2",
			Name:           "Priority 2",
			Enabled:        bifrost.Ptr(true),
			Priority:       2,
			CelExpression:  `true`,
			TargetProvider: "openai",
			TargetModel:    bifrost.Ptr("gpt-4o"),
		},
		{
			ID:             "rule-p1",
			Name:           "Priority 1",
			Enabled:        bifrost.Ptr(true),
			Priority:       1,
			CelExpression:  `true`,
			TargetProvider: "zed",
			TargetModel:    bifrost.Ptr("gpt-5-nano"),
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: rules}, nil)
	require.NoError(t, err)

	decision, err := engine.Evaluate(context.Background(), &EvaluationContext{})
	require.NoError(t, err)
	require.NotNil(t, decision)
	// Even if listed in any order, priority 1 should be evaluated first
	assert.Equal(t, "rule-p1", decision.MatchedRuleID)
	assert.Equal(t, schemas.ModelProvider("zed"), decision.TargetProvider)
}

func TestProxyEngine_DisabledRuleIgnored(t *testing.T) {
	rules := []configstoreTables.TableProxyRule{
		{
			ID:             "rule-disabled",
			Name:           "Disabled Rule",
			Enabled:        bifrost.Ptr(false),
			Priority:       1,
			CelExpression:  `true`,
			TargetProvider: "zed",
		},
	}

	engine, err := NewEngine(&mockRuleProvider{rules: rules}, nil)
	require.NoError(t, err)

	decision, err := engine.Evaluate(context.Background(), &EvaluationContext{})
	require.NoError(t, err)
	assert.Nil(t, decision)
}

func TestValidateCELExpression(t *testing.T) {
	// Valid boolean expressions
	assert.NoError(t, ValidateCELExpression(`system_prompt.contains("test")`))
	assert.NoError(t, ValidateCELExpression(`model == "gemini-3.8-flash-low"`))
	assert.NoError(t, ValidateCELExpression(`agent == "research" && headers["x-foo"] == "bar"`))

	// Invalid syntax
	assert.Error(t, ValidateCELExpression(`system_prompt.contains(`))

	// Non-boolean return type
	assert.Error(t, ValidateCELExpression(`system_prompt`))
	assert.Error(t, ValidateCELExpression(`1 + 2`))

	// Empty expression
	assert.Error(t, ValidateCELExpression(``))
}
