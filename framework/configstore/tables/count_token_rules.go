package tables

import (
	"strings"
	"time"

	"github.com/bytedance/sonic"
	bifrost "github.com/maximhq/bifrost/core"
	"gorm.io/gorm"
)

// TableCountTokenRule represents a routing rule scoped exclusively to POST /v1/count_tokens.
type TableCountTokenRule struct {
	ID             string         `gorm:"primaryKey;type:varchar(255)" json:"id"`
	ConfigHash     string         `gorm:"type:varchar(255)" json:"config_hash,omitempty"`
	Name           string         `gorm:"type:varchar(255);not null;uniqueIndex:idx_count_token_rule_name" json:"name"`
	Description    string         `gorm:"type:text" json:"description,omitempty"`
	Enabled        *bool          `gorm:"not null;default:true" json:"enabled,omitempty"`    // nil = true
	Priority       int            `gorm:"type:int;not null;default:0;index" json:"priority"` // Lower = evaluated first
	CelExpression  string         `gorm:"type:text;not null" json:"cel_expression"`
	Query          *string        `gorm:"type:text" json:"-"`
	ParsedQuery    map[string]any `gorm:"-" json:"query,omitempty"`
	TargetProvider string         `gorm:"type:varchar(100);not null" json:"target_provider"`
	TargetModel    *string        `gorm:"type:varchar(255)" json:"target_model,omitempty"`
	TargetKeyID    *string        `gorm:"type:varchar(255)" json:"target_key_id,omitempty"`
	CreatedAt      time.Time      `gorm:"index;not null" json:"created_at"`
	UpdatedAt      time.Time      `gorm:"index;not null" json:"updated_at"`
}

// TableName returns the table name for TableCountTokenRule.
func (TableCountTokenRule) TableName() string { return "count_token_rules" }

// EnabledValue returns whether the rule is enabled, treating nil as true (default).
func (r *TableCountTokenRule) EnabledValue() bool {
	if r == nil {
		return false
	}
	if r.Enabled == nil {
		return true
	}
	return *r.Enabled
}

// BeforeSave hook for TableCountTokenRule to serialize JSON fields.
func (r *TableCountTokenRule) BeforeSave(tx *gorm.DB) error {
	if len(r.ParsedQuery) > 0 {
		data, err := sonic.Marshal(r.ParsedQuery)
		if err != nil {
			return err
		}
		r.Query = bifrost.Ptr(string(data))
	} else {
		r.Query = nil
	}
	return nil
}

// AfterFind hook for TableCountTokenRule to deserialize JSON fields.
func (r *TableCountTokenRule) AfterFind(tx *gorm.DB) error {
	if r.Query != nil && strings.TrimSpace(*r.Query) != "" {
		if err := sonic.Unmarshal([]byte(*r.Query), &r.ParsedQuery); err != nil {
			return err
		}
	}
	return nil
}
