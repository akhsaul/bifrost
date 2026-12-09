package tables

import (
	"testing"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSearchTables_NewFieldsRoundTrip(t *testing.T) {
	provCfg := &schemas.SearchProviderConfig{
		Name:           "exa-prod",
		Type:           schemas.SearchProviderTypeService,
		ServiceType:    schemas.SearchServiceExa,
		TimeoutSeconds: 15,
		Keys: []schemas.SearchKey{
			{
				ID:       "k1",
				Name:     "primary",
				Value:    *schemas.NewSecretVar("exa-secret-1"),
				Weight:   2.0,
				Priority: 1,
			},
			{
				ID:       "k2",
				Name:     "backup",
				Value:    *schemas.NewSecretVar("exa-secret-2"),
				Weight:   1.0,
				Priority: 2,
			},
		},
	}

	row, err := NewTableSearchProvider(provCfg)
	require.NoError(t, err)
	require.NoError(t, row.BeforeSave(nil))
	require.NoError(t, row.AfterFind(nil))

	gotProv, err := row.ToConfig()
	require.NoError(t, err)
	assert.Equal(t, 15, gotProv.TimeoutSeconds)
	require.Len(t, gotProv.Keys, 2)
	assert.Equal(t, 1, gotProv.Keys[0].Priority)
	assert.Equal(t, 2, gotProv.Keys[1].Priority)
	assert.Equal(t, "exa-secret-1", gotProv.Keys[0].Value.GetValue())

	ruleCfg := &schemas.SearchRoutingRule{
		ID:            "rule-1",
		Name:          "Route Gemini Search to Exa",
		Enabled:       true,
		Scope:         "global",
		Strategy:      "priority",
		CelExpression: `model == "gemini-3.5-flash-lite"`,
		Targets: []schemas.SearchRoutingTarget{
			{TargetType: schemas.SearchTargetTypeService, Provider: "exa-prod", KeyID: "k1", Weight: 1, Priority: 1},
		},
		Fallbacks: []schemas.SearchRoutingFallback{
			{TargetType: schemas.SearchTargetTypeLLM, Provider: "gemini", Model: "gemini-2.5-flash", KeyID: "gem-k1"},
		},
	}

	ruleRow, err := NewTableSearchRoutingRule(ruleCfg)
	require.NoError(t, err)
	gotRule, err := ruleRow.ToConfig()
	require.NoError(t, err)
	require.Len(t, gotRule.Targets, 1)
	assert.Equal(t, schemas.SearchTargetTypeService, gotRule.Targets[0].TargetType)
	require.Len(t, gotRule.Fallbacks, 1)
	assert.Equal(t, schemas.SearchTargetTypeLLM, gotRule.Fallbacks[0].TargetType)
	assert.Equal(t, "gemini", gotRule.Fallbacks[0].Provider)
	assert.Equal(t, "gemini-2.5-flash", gotRule.Fallbacks[0].Model)
}
