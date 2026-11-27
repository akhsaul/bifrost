package configstore

import (
	"context"
	"path/filepath"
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

func TestMigrationAddProxyRulesQueryColumn(t *testing.T) {
	ctx := context.Background()

	// 1. Open an in-memory SQLite DB
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)

	// Ensure migrations table exists
	require.NoError(t, db.Exec(`CREATE TABLE IF NOT EXISTS migrations (id VARCHAR(255) PRIMARY KEY)`).Error)

	// 2. Simulate pre-existing proxy_rules table created WITHOUT the query column
	require.NoError(t, db.Exec(`
		CREATE TABLE proxy_rules (
			id VARCHAR(255) PRIMARY KEY,
			config_hash VARCHAR(255),
			name VARCHAR(255) NOT NULL,
			description TEXT,
			enabled BOOLEAN NOT NULL DEFAULT 1,
			priority INTEGER NOT NULL DEFAULT 0,
			cel_expression TEXT NOT NULL,
			target_provider VARCHAR(100) NOT NULL,
			target_model VARCHAR(255),
			target_reasoning_effort VARCHAR(50),
			target_key_id VARCHAR(255),
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)
	`).Error)

	// Mark add_proxy_rules_table as already applied
	require.NoError(t, db.Exec(`INSERT INTO migrations (id) VALUES ('add_proxy_rules_table')`).Error)

	// Verify query column does NOT exist yet
	var testInsertErr error
	testInsertErr = db.Exec(`INSERT INTO proxy_rules (id, name, cel_expression, target_provider, query, created_at, updated_at) VALUES ('1', 'test', 'true', 'zed', '{}', datetime('now'), datetime('now'))`).Error
	require.Error(t, testInsertErr, "Should fail because query column does not exist yet")
	assert.Contains(t, testInsertErr.Error(), "no column named query")

	// 3. Run migrationAddProxyRulesQueryColumn
	mockLogger := bifrost.NewDefaultLogger(schemas.LogLevelInfo)
	err = migrationAddProxyRulesQueryColumn(ctx, db, mockLogger)
	require.NoError(t, err)

	// 4. Verify that query column now exists and inserts succeed
	queryVal := `{"rules":[{"field":"agent","operator":"=","value":"research"}]}`
	rule := &tables.TableProxyRule{
		ID:            uuid.New().String(),
		Name:          "Test Proxy Rule",
		Priority:      1,
		CelExpression: `agent == "research"`,
		ParsedQuery: map[string]any{
			"rules": []any{map[string]any{"field": "agent", "operator": "=", "value": "research"}},
		},
		TargetProvider: bifrost.Ptr("zed"),
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	err = db.Select(
		"id", "config_hash", "name", "description", "enabled", "priority",
		"cel_expression", "query", "target_provider", "target_model",
		"target_reasoning_effort", "target_key_id", "created_at", "updated_at",
	).Create(rule).Error
	require.NoError(t, err, "Insert into proxy_rules with query column must succeed after migration")

	// 5. Query back and assert
	var loaded tables.TableProxyRule
	err = db.Select(
		"id", "config_hash", "name", "description", "enabled", "priority",
		"cel_expression", "query", "target_provider", "target_model",
		"target_reasoning_effort", "target_key_id", "created_at", "updated_at",
	).First(&loaded, "id = ?", rule.ID).Error
	require.NoError(t, err)
	assert.Equal(t, "Test Proxy Rule", loaded.Name)
	require.NotNil(t, loaded.Query)
	assert.JSONEq(t, queryVal, *loaded.Query)
}

func TestMigrationUpgradeProxyRulesParityAndRDBPersistence(t *testing.T) {
	ctx := context.Background()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "proxy_parity.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	require.NoError(t, db.Exec(`PRAGMA foreign_keys = ON`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE IF NOT EXISTS migrations (id VARCHAR(255) PRIMARY KEY)`).Error)
	require.NoError(t, db.Exec(`
		CREATE TABLE proxy_rules (
			id VARCHAR(255) PRIMARY KEY,
			config_hash VARCHAR(255),
			name VARCHAR(255) NOT NULL,
			description TEXT,
			enabled BOOLEAN NOT NULL DEFAULT 1,
			priority INTEGER NOT NULL DEFAULT 0,
			cel_expression TEXT NOT NULL,
			query TEXT,
			target_provider VARCHAR(100) NOT NULL,
			target_model VARCHAR(255),
			target_reasoning_effort VARCHAR(50),
			target_key_id VARCHAR(255),
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		)
	`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX idx_proxy_rule_name ON proxy_rules(name)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO migrations (id) VALUES ('add_proxy_rules_table'), ('add_proxy_rules_query_column')`).Error)
	require.NoError(t, db.Exec(`
		INSERT INTO proxy_rules (id, name, priority, cel_expression, target_provider, target_model, target_reasoning_effort, target_key_id, created_at, updated_at)
		VALUES ('legacy-1', 'Legacy Rule', 1, 'true', 'openai', 'gpt-5-nano', 'low', 'key-1', datetime('now'), datetime('now'))
	`).Error)

	mockLogger := bifrost.NewDefaultLogger(schemas.LogLevelInfo)
	require.NoError(t, migrationUpgradeProxyRulesParity(ctx, db, mockLogger))
	// Idempotent second run must succeed without duplicating backfilled rows.
	require.NoError(t, migrationUpgradeProxyRulesParity(ctx, db, mockLogger))

	var targets []tables.TableProxyTarget
	require.NoError(t, db.Find(&targets, "rule_id = ?", "legacy-1").Error)
	require.Len(t, targets, 1)
	assert.Equal(t, "openai", *targets[0].Provider)
	assert.Equal(t, "gpt-5-nano", *targets[0].Model)
	assert.Equal(t, "low", *targets[0].ReasoningEffort)
	assert.Equal(t, "key-1", *targets[0].KeyID)
	assert.Equal(t, 1.0, targets[0].Weight)

	// New rule without TargetProvider (multi-target style) must insert cleanly after NOT NULL relaxation.
	store := &RDBConfigStore{logger: mockLogger}
	store.db.Store(db)
	rule2 := &tables.TableProxyRule{
		ID:              "multi-1",
		Name:            "Multi Rule",
		Strategy:        "group_adaptive",
		Scope:           "global",
		Priority:        2,
		CelExpression:   `agent == "subagent"`,
		ParsedFallbacks: []tables.RoutingFallback{{Fallback: schemas.Fallback{Provider: schemas.OpenAI, Model: "gpt-4o"}}},
		ChainRule:       true,
		Targets: tables.NormalizeProxyTargetModels([]tables.TableProxyTarget{
			{
				Provider:        bifrost.Ptr("antigravity"),
				Weight:          1.0,
				ReasoningEffort: bifrost.Ptr("medium"),
				Models: []tables.TableRoutingTargetModel{
					{Model: "gemini-3-flash", Priority: 1},
					{Model: "gemini-3-pro", Priority: 2},
				},
			},
		}),
	}
	require.NoError(t, store.CreateProxyRule(ctx, rule2))

	loaded, err := store.GetProxyRule(ctx, "multi-1")
	require.NoError(t, err)
	require.Len(t, loaded.Targets, 2)
	assert.Equal(t, "medium", *loaded.Targets[0].ReasoningEffort)
	assert.Len(t, loaded.ParsedFallbacks, 1)

	// Verify caller transaction is honored cleanly in SQLite without deadlock and clears stale Fallbacks/Query.
	require.NoError(t, store.ExecuteTransaction(ctx, func(tx *gorm.DB) error {
		loaded.ParsedFallbacks = nil
		loaded.ParsedQuery = nil
		loaded.Targets = []tables.TableProxyTarget{{Provider: bifrost.Ptr("openai"), Model: bifrost.Ptr("gpt-4o"), Weight: 1.0}}
		return store.UpdateProxyRule(ctx, loaded, tx)
	}))
	reloaded, err := store.GetProxyRule(ctx, "multi-1")
	require.NoError(t, err)
	require.Len(t, reloaded.Targets, 1)
	assert.Empty(t, reloaded.ParsedFallbacks)
	assert.Nil(t, reloaded.Fallbacks)

	// Hash symmetry: legacy scalar vs normalized multi-target produce identical hash.
	legacyRule := tables.TableProxyRule{
		ID:             "hash-1",
		Name:           "Hash Test",
		CelExpression:  "true",
		TargetProvider: bifrost.Ptr("antigravity"),
		TargetModel:    bifrost.Ptr("gemini-3-flash"),
	}
	modernRule := tables.TableProxyRule{
		ID:            "hash-1",
		Name:          "Hash Test",
		Strategy:      "weighted",
		Scope:         "global",
		CelExpression: "true",
		Targets: []tables.TableProxyTarget{
			{Provider: bifrost.Ptr("antigravity"), Model: bifrost.Ptr("gemini-3-flash"), Weight: 1.0},
		},
	}
	h1, err := GenerateProxyRuleHash(legacyRule)
	require.NoError(t, err)
	h2, err := GenerateProxyRuleHash(modernRule)
	require.NoError(t, err)
	assert.Equal(t, h1, h2)

	// Delete inside caller transaction deletes rule and child targets.
	require.NoError(t, store.ExecuteTransaction(ctx, func(tx *gorm.DB) error {
		return store.DeleteProxyRule(ctx, "multi-1", tx)
	}))
	var remaining int64
	require.NoError(t, db.Model(&tables.TableProxyTarget{}).Where("rule_id = ?", "multi-1").Count(&remaining).Error)
	assert.Equal(t, int64(0), remaining)
}
