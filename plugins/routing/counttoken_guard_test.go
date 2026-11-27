package routing

import (
	"context"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/plugins/routing/rules"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPreRequestHook_SkipsWhenCountTokenRuleMatched(t *testing.T) {
	store, err := rules.NewLocalStore(context.Background(), rules.NewMockLogger(), nil)
	require.NoError(t, err)
	require.NoError(t, store.UpsertRule(context.Background(), &configstoreTables.TableRoutingRule{
		ID:            "general-alias-rule",
		Name:          "General Alias Rule",
		CelExpression: `model == "supermemory-fast"`,
		Targets: []configstoreTables.TableRoutingTarget{
			{
				Provider: bifrost.Ptr("openai"),
				Model:    bifrost.Ptr("gpt-4o-mini"),
				Weight:   1.0,
			},
		},
		Enabled:  bifrost.Ptr(true),
		Scope:    "global",
		Priority: 0,
	}))

	plugin, err := InitFromStore(context.Background(), nil, rules.NewMockLogger(), nil, store, NewMockGovernance())
	require.NoError(t, err)

	req := &schemas.BifrostRequest{
		RequestType: schemas.CountTokensRequest,
		CountTokensRequest: &schemas.BifrostResponsesRequest{
			Provider: schemas.Gemini,
			Model:    "gemini-2.5-flash",
		},
	}

	// Case 1: With BifrostContextKeyCountTokenRuleMatched set, PreRequestHook leaves the
	// count-token-rule destination intact and skips general routing rules.
	ctx := schemas.NewBifrostContext(context.Background(), time.Now())
	ctx.SetValue(schemas.BifrostContextKeyCountTokenRuleMatched, true)
	require.NoError(t, plugin.PreRequestHook(ctx, req))
	assert.Equal(t, schemas.Gemini, req.CountTokensRequest.Provider)
	assert.Equal(t, "gemini-2.5-flash", req.CountTokensRequest.Model)

	// Case 2: Without the flag, a matching general routing rule still mutates the request.
	req2 := &schemas.BifrostRequest{
		RequestType: schemas.CountTokensRequest,
		CountTokensRequest: &schemas.BifrostResponsesRequest{
			Model: "supermemory-fast",
		},
	}
	ctx2 := schemas.NewBifrostContext(context.Background(), time.Now())
	require.NoError(t, plugin.PreRequestHook(ctx2, req2))
	assert.Equal(t, schemas.OpenAI, req2.CountTokensRequest.Provider)
	assert.Equal(t, "gpt-4o-mini", req2.CountTokensRequest.Model)
}

func TestPreRequestHook_ProxyRuleMatchedSuppressesRoutingAndKeepsAllowlistAndLB(t *testing.T) {
	store, err := rules.NewLocalStore(context.Background(), rules.NewMockLogger(), nil)
	require.NoError(t, err)
	require.NoError(t, store.UpsertRule(context.Background(), &configstoreTables.TableRoutingRule{
		ID:            "routing-override",
		Name:          "Should Not Run",
		CelExpression: "true",
		Targets: []configstoreTables.TableRoutingTarget{
			{
				Provider: bifrost.Ptr("anthropic"),
				Model:    bifrost.Ptr("claude-sonnet-4"),
				Weight:   1.0,
			},
		},
		Enabled:  bifrost.Ptr(true),
		Scope:    "global",
		Priority: 0,
	}))

	mockGov := NewMockGovernance()
	plugin, err := InitFromStore(context.Background(), nil, rules.NewMockLogger(), nil, store, mockGov)
	require.NoError(t, err)

	req := &schemas.BifrostRequest{
		RequestType: schemas.ResponsesRequest,
		ResponsesRequest: &schemas.BifrostResponsesRequest{
			Provider: schemas.OpenAI,
			Model:    "gpt-5-nano",
		},
	}

	ctx := schemas.NewBifrostContext(context.Background(), time.Now())
	ctx.SetValue(schemas.BifrostContextKeyProxyRuleMatched, true)
	require.NoError(t, plugin.PreRequestHook(ctx, req))

	// Routing rule override was suppressed.
	assert.Equal(t, schemas.OpenAI, req.ResponsesRequest.Provider)
	assert.Equal(t, "gpt-5-nano", req.ResponsesRequest.Model)
	// PublishRoutingAllowlist and LoadBalanceProvider still executed.
	assert.Equal(t, []string{"gpt-5-nano"}, mockGov.AllowlistModels)
	assert.Equal(t, []string{"gpt-5-nano"}, mockGov.LoadBalancedModels)
}
