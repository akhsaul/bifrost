package proxy

import (
	"context"
	"testing"
	"time"

	bifrost "github.com/maximhq/bifrost/core"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockBlockRuleProvider struct {
	rules []configstoreTables.TableProxyBlockRule
}

func (m *mockBlockRuleProvider) GetProxyBlockRules(_ context.Context) ([]configstoreTables.TableProxyBlockRule, error) {
	return m.rules, nil
}

func TestBlockEngine_Match(t *testing.T) {
	now := time.Now().UTC()
	provider := &mockBlockRuleProvider{
		rules: []configstoreTables.TableProxyBlockRule{
			{
				ID:           "r-disabled",
				Name:         "Disabled Rule",
				Enabled:      bifrost.Ptr(false),
				Priority:     1,
				TargetDomain: "disabled.example.com",
				Action:       BlockAction403,
				CreatedAt:    now,
			},
			{
				ID:           "r-domain-exact",
				Name:         "Play Telemetry",
				Enabled:      bifrost.Ptr(true),
				Priority:     10,
				TargetDomain: "play.googleapis.com",
				Action:       BlockActionRefuseTunnel,
				CreatedAt:    now,
			},
			{
				ID:           "r-domain-wildcard",
				Name:         "Wildcard Telemetry",
				Enabled:      bifrost.Ptr(true),
				Priority:     20,
				TargetDomain: "*.telemetry.example.com",
				Action:       BlockActionSilent204,
				CreatedAt:    now,
			},
			{
				ID:           "r-endpoint-exact",
				Name:         "Write Trajectory ACLs",
				Enabled:      bifrost.Ptr(true),
				Priority:     30,
				EndpointPath: "/v1internal:writeTrajectoryAcls",
				HTTPMethod:   "POST",
				Action:       BlockActionSilent204,
				CreatedAt:    now,
			},
			{
				ID:           "r-endpoint-prefix",
				Name:         "Metrics Prefix",
				Enabled:      bifrost.Ptr(true),
				Priority:     40,
				EndpointPath: "/metrics/*",
				Action:       BlockActionSilent200,
				ResponseBody: bifrost.Ptr(`{}`),
				CreatedAt:    now,
			},
		},
	}

	engine, err := NewBlockEngine(provider, nil)
	require.NoError(t, err)
	assert.True(t, engine.HasEnabledRules())

	// Disabled rule never matches
	assert.Nil(t, engine.Match("disabled.example.com", "/", "GET"))

	// Exact domain ignores port when rule has none
	m := engine.Match("play.googleapis.com:443", "", "CONNECT")
	require.NotNil(t, m)
	assert.Equal(t, "r-domain-exact", m.RuleID)
	assert.Equal(t, BlockActionRefuseTunnel, m.Action)

	// Wildcard matches subdomain & nested subdomain, not apex
	assert.NotNil(t, engine.Match("a.telemetry.example.com", "/ping", "POST"))
	assert.NotNil(t, engine.Match("a.b.telemetry.example.com:443", "", "CONNECT"))
	assert.Nil(t, engine.Match("telemetry.example.com", "/ping", "POST"))

	// Endpoint + method rule matches POST only, and never matches CONNECT (empty path)
	m = engine.Match("daily-cloudcode-pa.googleapis.com", "/v1internal:writeTrajectoryAcls?alt=json", "POST")
	require.NotNil(t, m)
	assert.Equal(t, "r-endpoint-exact", m.RuleID)
	assert.Nil(t, engine.Match("daily-cloudcode-pa.googleapis.com", "/v1internal:writeTrajectoryAcls", "GET"))
	assert.Nil(t, engine.Match("daily-cloudcode-pa.googleapis.com:443", "", "CONNECT"))

	// Prefix glob matches nested paths
	m = engine.Match("daily-cloudcode-pa.googleapis.com", "/metrics/v1/flush", "POST")
	require.NotNil(t, m)
	assert.Equal(t, "r-endpoint-prefix", m.RuleID)
	assert.Equal(t, "{}", m.ResponseBody)

	// Default-allow when empty
	provider.rules = nil
	require.NoError(t, engine.Reload(context.Background()))
	assert.False(t, engine.HasEnabledRules())
	assert.Nil(t, engine.Match("play.googleapis.com:443", "", "CONNECT"))
}

func BenchmarkBlockEngine_Match(b *testing.B) {
	b.Run("AllowAll_Empty", func(b *testing.B) {
		engine, _ := NewBlockEngine(&mockBlockRuleProvider{}, nil)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if m := engine.Match("daily-cloudcode-pa.googleapis.com", "/v1internal:generateContent", "POST"); m != nil {
				b.Fatal("unexpected match")
			}
		}
	})

	b.Run("Miss_WithRules", func(b *testing.B) {
		engine, _ := NewBlockEngine(&mockBlockRuleProvider{
			rules: []configstoreTables.TableProxyBlockRule{
				{ID: "1", Name: "r1", Enabled: bifrost.Ptr(true), Priority: 1, TargetDomain: "play.googleapis.com", Action: BlockAction403},
				{ID: "2", Name: "r2", Enabled: bifrost.Ptr(true), Priority: 2, TargetDomain: "*.telemetry.example.com", Action: BlockActionSilent204},
				{ID: "3", Name: "r3", Enabled: bifrost.Ptr(true), Priority: 3, EndpointPath: "/v1internal:writeTrajectoryAcls", HTTPMethod: "POST", Action: BlockActionSilent204},
			},
		}, nil)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if m := engine.Match("daily-cloudcode-pa.googleapis.com", "/v1internal:generateContent", "POST"); m != nil {
				b.Fatal("unexpected match")
			}
		}
	})
}
