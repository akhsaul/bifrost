package configstore

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestCountTokenRules_MigrationAndCRUD(t *testing.T) {
	ctx := context.Background()

	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, db.Exec(`CREATE TABLE IF NOT EXISTS migrations (id VARCHAR(255) PRIMARY KEY)`).Error)

	mockLogger := bifrost.NewDefaultLogger(schemas.LogLevelInfo)
	require.NoError(t, migrationAddCountTokenRulesTable(ctx, db, mockLogger))

	store := &RDBConfigStore{logger: mockLogger}
	store.db.Store(db)

	now := time.Now().UTC()
	ruleLowPrio := &tables.TableCountTokenRule{
		ID:             uuid.New().String(),
		Name:           "Alias Supermemory Heavy",
		Description:    "Route heavy alias to Anthropic",
		Enabled:        bifrost.Ptr(true),
		Priority:       10,
		CelExpression:  `model == "supermemory-heavy"`,
		ParsedQuery:    map[string]any{"combinator": "and", "rules": []any{map[string]any{"field": "model", "operator": "=", "value": "supermemory-heavy"}}},
		TargetProvider: "anthropic",
		TargetModel:    bifrost.Ptr("claude-sonnet-4-5"),
		TargetKeyID:    bifrost.Ptr("key-123"),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	ruleHighPrio := &tables.TableCountTokenRule{
		ID:             uuid.New().String(),
		Name:           "Alias Supermemory Fast",
		Enabled:        bifrost.Ptr(true),
		Priority:       1,
		CelExpression:  `model == "supermemory-fast"`,
		TargetProvider: "gemini",
		TargetModel:    bifrost.Ptr("gemini-2.5-flash"),
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	require.NoError(t, store.CreateCountTokenRule(ctx, ruleLowPrio))
	require.NoError(t, store.CreateCountTokenRule(ctx, ruleHighPrio))

	// Priority ASC ordering
	all, err := store.GetCountTokenRules(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, ruleHighPrio.ID, all[0].ID)
	assert.Equal(t, ruleLowPrio.ID, all[1].ID)
	require.NotNil(t, all[1].ParsedQuery)
	assert.Equal(t, "and", all[1].ParsedQuery["combinator"])

	// Fetch by ID
	loaded, err := store.GetCountTokenRule(ctx, ruleLowPrio.ID)
	require.NoError(t, err)
	assert.Equal(t, "anthropic", loaded.TargetProvider)
	require.NotNil(t, loaded.TargetModel)
	assert.Equal(t, "claude-sonnet-4-5", *loaded.TargetModel)
	require.NotNil(t, loaded.TargetKeyID)
	assert.Equal(t, "key-123", *loaded.TargetKeyID)

	// Update: clear TargetModel, TargetKeyID, and ParsedQuery
	loaded.TargetModel = nil
	loaded.TargetKeyID = nil
	loaded.ParsedQuery = nil
	loaded.CelExpression = `headers["x-client"] == "gomemory"`
	require.NoError(t, store.UpdateCountTokenRule(ctx, loaded))

	reloaded, err := store.GetCountTokenRule(ctx, ruleLowPrio.ID)
	require.NoError(t, err)
	assert.Nil(t, reloaded.TargetModel)
	assert.Nil(t, reloaded.TargetKeyID)
	assert.Nil(t, reloaded.ParsedQuery)
	assert.Equal(t, `headers["x-client"] == "gomemory"`, reloaded.CelExpression)

	// Delete & verify ErrNotFound
	require.NoError(t, store.DeleteCountTokenRule(ctx, ruleLowPrio.ID))
	_, err = store.GetCountTokenRule(ctx, ruleLowPrio.ID)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.ErrorIs(t, store.DeleteCountTokenRule(ctx, ruleLowPrio.ID), ErrNotFound)
}
