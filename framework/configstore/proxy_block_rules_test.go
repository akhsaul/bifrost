package configstore

import (
	"context"
	"path/filepath"
	"testing"

	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProxyBlockRules_MigrationAndCRUD(t *testing.T) {
	ctx := context.Background()
	store, err := NewConfigStore(ctx, &Config{
		Enabled: true,
		Type:    ConfigStoreTypeSQLite,
		Config:  &SQLiteConfig{Path: filepath.Join(t.TempDir(), "config.db")},
	}, bifrost.NewDefaultLogger(schemas.LogLevelWarn))
	require.NoError(t, err)
	defer store.Close(ctx)

	// Default-allow: initial blocklist is empty
	initial, err := store.GetProxyBlockRules(ctx)
	require.NoError(t, err)
	assert.Empty(t, initial)

	rule := &tables.TableProxyBlockRule{
		ID:           "br-1",
		Name:         "Block Play Telemetry",
		Description:  "Drop play.googleapis.com telemetry",
		Enabled:      bifrost.Ptr(true),
		Priority:     10,
		TargetDomain: "play.googleapis.com",
		Action:       tables.ProxyBlockActionRefuseTunnel,
	}
	require.NoError(t, tables.NormalizeAndValidateProxyBlockRule(rule))
	require.NoError(t, store.CreateProxyBlockRule(ctx, rule))

	// Duplicate name conflicts
	dup := &tables.TableProxyBlockRule{
		ID:           "br-dup",
		Name:         "Block Play Telemetry",
		TargetDomain: "other.googleapis.com",
		Action:       tables.ProxyBlockAction403,
	}
	require.ErrorIs(t, store.CreateProxyBlockRule(ctx, dup), ErrAlreadyExists)

	got, err := store.GetProxyBlockRule(ctx, "br-1")
	require.NoError(t, err)
	assert.Equal(t, "Block Play Telemetry", got.Name)
	assert.Equal(t, "play.googleapis.com", got.TargetDomain)
	assert.True(t, got.EnabledValue())

	// Update toggle & action
	got.Enabled = bifrost.Ptr(false)
	got.Action = tables.ProxyBlockActionSilent204
	require.NoError(t, tables.NormalizeAndValidateProxyBlockRule(got))
	require.NoError(t, store.UpdateProxyBlockRule(ctx, got))

	updated, err := store.GetProxyBlockRule(ctx, "br-1")
	require.NoError(t, err)
	assert.False(t, updated.EnabledValue())
	assert.Equal(t, tables.ProxyBlockActionSilent204, updated.Action)

	all, err := store.GetProxyBlockRules(ctx)
	require.NoError(t, err)
	assert.Len(t, all, 1)

	require.NoError(t, store.DeleteProxyBlockRule(ctx, "br-1"))
	_, err = store.GetProxyBlockRule(ctx, "br-1")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestNormalizeAndValidateProxyBlockRule(t *testing.T) {
	t.Run("requires target_domain or endpoint_path", func(t *testing.T) {
		err := tables.NormalizeAndValidateProxyBlockRule(&tables.TableProxyBlockRule{
			Name:   "Missing matcher",
			Action: tables.ProxyBlockAction403,
		})
		require.Error(t, err)
	})

	t.Run("rejects scheme in target_domain and query in endpoint_path", func(t *testing.T) {
		err := tables.NormalizeAndValidateProxyBlockRule(&tables.TableProxyBlockRule{
			Name:         "Bad domain",
			TargetDomain: "https://play.googleapis.com",
			Action:       tables.ProxyBlockAction403,
		})
		require.Error(t, err)

		err = tables.NormalizeAndValidateProxyBlockRule(&tables.TableProxyBlockRule{
			Name:         "Bad path",
			EndpointPath: "/v1internal:foo?bar=1",
			Action:       tables.ProxyBlockAction403,
		})
		require.Error(t, err)
	})

	t.Run("normalizes domain case and method", func(t *testing.T) {
		r := &tables.TableProxyBlockRule{
			Name:         "  Telemetry  ",
			TargetDomain: "  *.Telemetry.Example.COM ",
			EndpointPath: "/metrics/*",
			HTTPMethod:   "post",
			Action:       tables.ProxyBlockActionSilent200,
			ResponseBody: bifrost.Ptr("{}"),
		}
		require.NoError(t, tables.NormalizeAndValidateProxyBlockRule(r))
		assert.Equal(t, "Telemetry", r.Name)
		assert.Equal(t, "*.telemetry.example.com", r.TargetDomain)
		assert.Equal(t, "POST", r.HTTPMethod)
	})
}
