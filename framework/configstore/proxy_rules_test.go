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
		ID:             uuid.New().String(),
		Name:           "Test Proxy Rule",
		Priority:       1,
		CelExpression:  `agent == "research"`,
		Query:          &queryVal,
		TargetProvider: "zed",
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
	}

	err = db.Create(rule).Error
	require.NoError(t, err, "Insert into proxy_rules with query column must succeed after migration")

	// 5. Query back and assert
	var loaded tables.TableProxyRule
	err = db.First(&loaded, "id = ?", rule.ID).Error
	require.NoError(t, err)
	assert.Equal(t, "Test Proxy Rule", loaded.Name)
	require.NotNil(t, loaded.Query)
	assert.Equal(t, queryVal, *loaded.Query)
}
