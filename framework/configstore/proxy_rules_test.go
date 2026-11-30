package configstore

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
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
		"target_key_id", "created_at", "updated_at",
	).Create(rule).Error
	require.NoError(t, err, "Insert into proxy_rules with query column must succeed after migration")

	// 5. Query back and assert
	var loaded tables.TableProxyRule
	err = db.Select(
		"id", "config_hash", "name", "description", "enabled", "priority",
		"cel_expression", "query", "target_provider", "target_model",
		"target_key_id", "created_at", "updated_at",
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
				Provider: bifrost.Ptr("antigravity"),
				Weight:   1.0,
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

func newPriorityTestRule(name string, priority int, scope string, scopeID *string) *tables.TableProxyRule {
	return &tables.TableProxyRule{
		ID:            uuid.NewString(),
		Name:          name,
		Strategy:      "weighted",
		Scope:         scope,
		ScopeID:       scopeID,
		Priority:      priority,
		CelExpression: "true",
		Targets:       []tables.TableProxyTarget{{Provider: bifrost.Ptr("openai"), Weight: 1.0}},
	}
}

func countProxyRules(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Model(&tables.TableProxyRule{}).Count(&n).Error)
	return n
}

func TestCreateProxyRule_PriorityUniquePerScope(t *testing.T) {
	ctx := context.Background()
	store, db := setupFullMigrationDB(t)

	require.NoError(t, store.CreateProxyRule(ctx, newPriorityTestRule("a", 0, "global", nil)))

	// Same scope and priority, including the omitted (0) priority, is rejected.
	err := store.CreateProxyRule(ctx, newPriorityTestRule("b", 0, "global", nil))
	require.ErrorIs(t, err, ErrProxyRulePriorityTaken)
	require.ErrorIs(t, err, ErrAlreadyExists)
	assert.EqualValues(t, 1, countProxyRules(t, db))

	// A free priority, and the same priority in another scope or scope ID, are accepted.
	require.NoError(t, store.CreateProxyRule(ctx, newPriorityTestRule("c", 1, "global", nil)))
	require.NoError(t, store.CreateProxyRule(ctx, newPriorityTestRule("d", 0, "virtual_key", bifrost.Ptr("vk-1"))))
	require.NoError(t, store.CreateProxyRule(ctx, newPriorityTestRule("e", 0, "virtual_key", bifrost.Ptr("vk-2"))))
	err = store.CreateProxyRule(ctx, newPriorityTestRule("f", 0, "virtual_key", bifrost.Ptr("vk-1")))
	require.ErrorIs(t, err, ErrProxyRulePriorityTaken)
}

func TestCreateProxyRule_DisabledRuleStillConflictsAndDeleteFreesPriority(t *testing.T) {
	ctx := context.Background()
	store, _ := setupFullMigrationDB(t)

	disabled := newPriorityTestRule("a", 5, "global", nil)
	disabled.Enabled = bifrost.Ptr(false)
	require.NoError(t, store.CreateProxyRule(ctx, disabled))
	require.ErrorIs(t, store.CreateProxyRule(ctx, newPriorityTestRule("b", 5, "global", nil)), ErrProxyRulePriorityTaken)

	require.NoError(t, store.DeleteProxyRule(ctx, disabled.ID))
	require.NoError(t, store.CreateProxyRule(ctx, newPriorityTestRule("b", 5, "global", nil)))
}

func TestCreateProxyRule_ConcurrentSamePriorityOnlyOneWins(t *testing.T) {
	ctx := context.Background()
	store, db := setupFullMigrationDB(t)

	const workers = 20
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = store.CreateProxyRule(ctx, newPriorityTestRule(fmt.Sprintf("r-%d", i), 7, "global", nil))
		}(i)
	}
	wg.Wait()

	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
		}
	}
	assert.Equal(t, 1, succeeded, "errors: %v", errs)
	assert.EqualValues(t, 1, countProxyRules(t, db))
}

func TestUpdateProxyRule_PriorityUniquePerScope(t *testing.T) {
	ctx := context.Background()
	store, _ := setupFullMigrationDB(t)

	first := newPriorityTestRule("first", 0, "global", nil)
	second := newPriorityTestRule("second", 1, "global", nil)
	other := newPriorityTestRule("other", 0, "virtual_key", bifrost.Ptr("vk-1"))
	for _, r := range []*tables.TableProxyRule{first, second, other} {
		require.NoError(t, store.CreateProxyRule(ctx, r))
	}

	// Moving into a taken priority is rejected and leaves the stored rule unchanged.
	moved := newPriorityTestRule("second", 0, "global", nil)
	moved.ID = second.ID
	require.ErrorIs(t, store.UpdateProxyRule(ctx, moved), ErrProxyRulePriorityTaken)
	stored, err := store.GetProxyRule(ctx, second.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, stored.Priority)

	// Saving with an unchanged priority and scope does not conflict with itself.
	same := newPriorityTestRule("first renamed", 0, "global", nil)
	same.ID = first.ID
	require.NoError(t, store.UpdateProxyRule(ctx, same))

	// Moving into a scope that already holds the priority is rejected.
	rescoped := newPriorityTestRule("second", 1, "virtual_key", bifrost.Ptr("vk-1"))
	rescoped.ID = second.ID
	require.NoError(t, store.UpdateProxyRule(ctx, rescoped), "priority 1 is free in vk-1")
	rescoped.Priority = 0
	require.ErrorIs(t, store.UpdateProxyRule(ctx, rescoped), ErrProxyRulePriorityTaken)

	// A free priority is accepted.
	rescoped.Priority = 9
	require.NoError(t, store.UpdateProxyRule(ctx, rescoped))
}

func TestUpdateProxyRule_ExistingDuplicatesStayEditable(t *testing.T) {
	ctx := context.Background()
	store, db := setupFullMigrationDB(t)

	// Seed two rules sharing a slot directly, bypassing the check.
	a := newPriorityTestRule("a", 3, "global", nil)
	b := newPriorityTestRule("b", 3, "global", nil)
	free := newPriorityTestRule("free", 4, "global", nil)
	for _, r := range []*tables.TableProxyRule{a, b, free} {
		targets := r.Targets
		r.Targets = nil
		require.NoError(t, db.Omit("Targets").Create(r).Error)
		r.Targets = targets
	}
	rules, err := store.GetProxyRules(ctx)
	require.NoError(t, err)
	require.Len(t, rules, 3)

	// Editing without touching priority or scope succeeds.
	edited := newPriorityTestRule("a edited", 3, "global", nil)
	edited.ID = a.ID
	require.NoError(t, store.UpdateProxyRule(ctx, edited))

	// Moving to a free priority succeeds, moving to another taken one is rejected.
	edited.Priority = 10
	require.NoError(t, store.UpdateProxyRule(ctx, edited))
	edited.Priority = 4
	require.ErrorIs(t, store.UpdateProxyRule(ctx, edited), ErrProxyRulePriorityTaken)
}
