package tables

import (
	"strings"
	"time"

	"github.com/bytedance/sonic"
	bifrost "github.com/maximhq/bifrost/core"
	"gorm.io/gorm"
)

// TableProxyRule represents a proxy rule for routing incoming requests on specific endpoints.
type TableProxyRule struct {
	ID                    string         `gorm:"primaryKey;type:varchar(255)" json:"id"`
	ConfigHash            string         `gorm:"type:varchar(255)" json:"config_hash,omitempty"`
	Name                  string         `gorm:"type:varchar(255);not null;uniqueIndex:idx_proxy_rule_name" json:"name"`
	Description           string         `gorm:"type:text" json:"description,omitempty"`
	Enabled               *bool          `gorm:"not null;default:true" json:"enabled,omitempty"` // nil = true
	Priority              int            `gorm:"type:int;not null;default:0;index" json:"priority"` // Lower = evaluated first
	CelExpression         string         `gorm:"type:text;not null" json:"cel_expression"` // CEL condition e.g. system_prompt.contains("Research")
	Query                 *string        `gorm:"type:text" json:"-"`
	ParsedQuery           map[string]any `gorm:"-" json:"query,omitempty"`
	TargetProvider        string         `gorm:"type:varchar(100);not null" json:"target_provider"` // e.g. "zed", "antigravity", "openai"
	TargetModel           *string        `gorm:"type:varchar(255)" json:"target_model,omitempty"` // e.g. "gpt-5-nano"
	TargetReasoningEffort *string        `gorm:"type:varchar(50)" json:"target_reasoning_effort,omitempty"` // e.g. "low"
	TargetKeyID           *string        `gorm:"type:varchar(255)" json:"target_key_id,omitempty"` // optional pinned key
	CreatedAt             time.Time      `gorm:"index;not null" json:"created_at"`
	UpdatedAt             time.Time      `gorm:"index;not null" json:"updated_at"`
}

// TableName returns the table name for TableProxyRule.
func (TableProxyRule) TableName() string { return "proxy_rules" }

// EnabledValue returns whether the rule is enabled, treating nil as true (default).
func (r *TableProxyRule) EnabledValue() bool {
	if r == nil {
		return false
	}
	if r.Enabled == nil {
		return true
	}
	return *r.Enabled
}

// BeforeSave hook for TableProxyRule to serialize JSON fields
func (r *TableProxyRule) BeforeSave(tx *gorm.DB) error {
	if r.ParsedQuery != nil {
		data, err := sonic.Marshal(r.ParsedQuery)
		if err != nil {
			return err
		}
		r.Query = bifrost.Ptr(string(data))
	} else if r.Query != nil && strings.TrimSpace(*r.Query) != "" {
		_ = sonic.Unmarshal([]byte(*r.Query), &r.ParsedQuery)
	}
	return nil
}

// AfterFind hook for TableProxyRule to deserialize JSON fields
func (r *TableProxyRule) AfterFind(tx *gorm.DB) error {
	if r.Query != nil && strings.TrimSpace(*r.Query) != "" {
		if err := sonic.Unmarshal([]byte(*r.Query), &r.ParsedQuery); err != nil {
			return err
		}
	}
	return nil
}
