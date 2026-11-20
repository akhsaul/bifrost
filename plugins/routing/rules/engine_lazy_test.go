package rules

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/stretchr/testify/require"
)

func TestLazyCELVariables_EffortLastUserMessageTotalTokens(t *testing.T) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx.Cancel()
	store, err := newTestRuleStore()
	require.NoError(t, err)
	gov := NewMockGovernanceStore()
	depth := DefaultChainMaxDepth
	engine, err := NewEngine(store, gov, NewMockLogger(), &depth)
	require.NoError(t, err)

	enabled := true
	targetProvider := "anthropic"
	targetModel := "claude-sonnet-4-5"

	err = store.UpsertRule(context.Background(), &configstoreTables.TableRoutingRule{
		ID:            "rule-effort-tokens",
		Name:          "High effort and large prompt",
		Scope:         "global",
		Priority:      1,
		Enabled:       &enabled,
		CelExpression: `effort == "high" && total_tokens > 4000 && last_user_message.contains("refactor")`,
		Targets: []configstoreTables.TableRoutingTarget{
			{Provider: &targetProvider, Model: &targetModel, Weight: 1.0},
		},
	})
	require.NoError(t, err)

	t.Run("skips total_tokens and last_user_message when effort does not match", func(t *testing.T) {
		var effortCalls, lastMsgCalls, totalTokensCalls atomic.Int32
		decision, evalErr := engine.EvaluateRoutingRules(ctx, &EvaluationContext{
			Provider: schemas.OpenAI,
			Model:    "gpt-5",
			ComputeEffort: func() string {
				effortCalls.Add(1)
				return "low"
			},
			ComputeLastUserMessage: func() string {
				lastMsgCalls.Add(1)
				return "please refactor this"
			},
			ComputeTotalTokens: func(_ schemas.ModelProvider, _ string) (int64, bool) {
				totalTokensCalls.Add(1)
				return 9000, true
			},
		})
		require.NoError(t, evalErr)
		require.Nil(t, decision)
		require.Equal(t, int32(1), effortCalls.Load())
		require.Equal(t, int32(0), lastMsgCalls.Load())
		require.Equal(t, int32(0), totalTokensCalls.Load())
	})

	t.Run("evaluates all three once and matches when all conditions hold", func(t *testing.T) {
		var effortCalls, lastMsgCalls, totalTokensCalls atomic.Int32
		decision, evalErr := engine.EvaluateRoutingRules(ctx, &EvaluationContext{
			Provider: schemas.OpenAI,
			Model:    "gpt-5",
			ComputeEffort: func() string {
				effortCalls.Add(1)
				return "high"
			},
			ComputeLastUserMessage: func() string {
				lastMsgCalls.Add(1)
				return "please refactor this module"
			},
			ComputeTotalTokens: func(_ schemas.ModelProvider, _ string) (int64, bool) {
				totalTokensCalls.Add(1)
				return 8500, true
			},
		})
		require.NoError(t, evalErr)
		require.NotNil(t, decision)
		require.Equal(t, "anthropic", decision.Provider)
		require.Equal(t, "claude-sonnet-4-5", decision.Model)
		require.Equal(t, int32(1), effortCalls.Load())
		require.Equal(t, int32(1), lastMsgCalls.Load())
		require.Equal(t, int32(1), totalTokensCalls.Load())
	})
}

func TestLazyCELVariables_NotCalledWhenUnreferencedOrUnavailable(t *testing.T) {
	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	defer ctx.Cancel()
	store, err := newTestRuleStore()
	require.NoError(t, err)
	gov := NewMockGovernanceStore()
	depth := DefaultChainMaxDepth
	engine, err := NewEngine(store, gov, NewMockLogger(), &depth)
	require.NoError(t, err)

	enabled := true
	targetProvider := "openai"
	targetModel := "gpt-4o-mini"

	t.Run("never called when rule only checks model", func(t *testing.T) {
		require.NoError(t, store.UpsertRule(context.Background(), &configstoreTables.TableRoutingRule{
			ID:            "rule-model-only",
			Name:          "Model only",
			Scope:         "global",
			Priority:      1,
			Enabled:       &enabled,
			CelExpression: `model == "gpt-4o"`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: &targetProvider, Model: &targetModel, Weight: 1.0}},
		}))

		var effortCalls, lastMsgCalls, totalTokensCalls atomic.Int32
		decision, evalErr := engine.EvaluateRoutingRules(ctx, &EvaluationContext{
			Provider: schemas.OpenAI,
			Model:    "gpt-4o",
			ComputeEffort: func() string {
				effortCalls.Add(1)
				return "high"
			},
			ComputeLastUserMessage: func() string {
				lastMsgCalls.Add(1)
				return "hello"
			},
			ComputeTotalTokens: func(_ schemas.ModelProvider, _ string) (int64, bool) {
				totalTokensCalls.Add(1)
				return 100, true
			},
		})
		require.NoError(t, evalErr)
		require.NotNil(t, decision)
		require.Equal(t, int32(0), effortCalls.Load())
		require.Equal(t, int32(0), lastMsgCalls.Load())
		require.Equal(t, int32(0), totalTokensCalls.Load())
	})

	t.Run("unavailable total_tokens does not match less-than predicate", func(t *testing.T) {
		require.NoError(t, store.DeleteRule(context.Background(), "rule-model-only"))
		require.NoError(t, store.UpsertRule(context.Background(), &configstoreTables.TableRoutingRule{
			ID:            "rule-small-tokens",
			Name:          "Small tokens",
			Scope:         "global",
			Priority:      1,
			Enabled:       &enabled,
			CelExpression: `total_tokens < 4000`,
			Targets:       []configstoreTables.TableRoutingTarget{{Provider: &targetProvider, Model: &targetModel, Weight: 1.0}},
		}))

		decision, evalErr := engine.EvaluateRoutingRules(ctx, &EvaluationContext{
			Provider: schemas.OpenAI,
			Model:    "gpt-4o",
			ComputeTotalTokens: func(_ schemas.ModelProvider, _ string) (int64, bool) {
				return 0, false
			},
		})
		require.NoError(t, evalErr)
		require.Nil(t, decision)
	})
}
