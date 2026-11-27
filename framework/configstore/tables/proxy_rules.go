package tables

import (
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/google/uuid"
	bifrost "github.com/maximhq/bifrost/core"
	"gorm.io/gorm"
)

// TableProxyTarget represents a single target entry associated with a TableProxyRule.
type TableProxyTarget struct {
	ID              string                    `gorm:"primaryKey;type:varchar(255)" json:"id,omitempty"`
	RuleID          string                    `gorm:"type:varchar(255);not null;index" json:"-"`
	Provider        *string                   `gorm:"type:varchar(255)" json:"provider,omitempty"`
	Model           *string                   `gorm:"type:varchar(255)" json:"model,omitempty"`
	Models          []TableRoutingTargetModel `gorm:"-" json:"models,omitempty"` // transient input for group_adaptive multi-model expansion
	KeyID           *string                   `gorm:"type:varchar(255)" json:"key_id,omitempty"`
	ProviderKeyName *string                   `gorm:"-" json:"provider_key_name,omitempty"` // config-only alias; resolved to key_id at load
	Weight          float64                   `gorm:"not null;default:1.0" json:"weight"`
	Priority        *int                      `gorm:"type:int" json:"priority,omitempty"`
	TTFTTimeoutMs   *int                      `gorm:"type:int" json:"ttft_timeout_ms,omitempty"`
	ReasoningEffort *string                   `gorm:"type:varchar(50)" json:"reasoning_effort,omitempty"`
}

// TableName returns the table name for TableProxyTarget.
func (TableProxyTarget) TableName() string { return "proxy_targets" }

// BeforeCreate ensures each proxy target row has a primary key ID.
func (t *TableProxyTarget) BeforeCreate(_ *gorm.DB) error {
	if strings.TrimSpace(t.ID) == "" {
		t.ID = uuid.NewString()
	}
	return nil
}

// TableProxyRule represents a proxy rule for routing incoming Antigravity proxy requests.
type TableProxyRule struct {
	ID              string             `gorm:"primaryKey;type:varchar(255)" json:"id"`
	ConfigHash      string             `gorm:"type:varchar(255)" json:"config_hash,omitempty"`
	Name            string             `gorm:"type:varchar(255);not null;uniqueIndex:idx_proxy_rule_name_scope,priority:1" json:"name"`
	Description     string             `gorm:"type:text" json:"description,omitempty"`
	Enabled         *bool              `gorm:"not null;default:true" json:"enabled,omitempty"` // nil = true
	Strategy        string             `gorm:"type:varchar(50);not null;default:'weighted'" json:"strategy,omitempty"`
	Priority        int                `gorm:"type:int;not null;default:0;index" json:"priority"` // Lower = evaluated first
	CelExpression   string             `gorm:"type:text;not null" json:"cel_expression"`          // CEL condition e.g. system_prompt.contains("Research")
	Targets         []TableProxyTarget `gorm:"foreignKey:RuleID;constraint:OnDelete:CASCADE" json:"targets,omitempty"`
	Fallbacks       *string            `gorm:"type:text" json:"-"`
	ParsedFallbacks []RoutingFallback  `gorm:"-" json:"fallbacks,omitempty"`
	Query           *string            `gorm:"type:text" json:"-"`
	ParsedQuery     map[string]any     `gorm:"-" json:"query,omitempty"`
	Scope           string             `gorm:"type:varchar(50);not null;default:'global';uniqueIndex:idx_proxy_rule_name_scope,priority:2" json:"scope"`
	ScopeID         *string            `gorm:"type:varchar(255);uniqueIndex:idx_proxy_rule_name_scope,priority:3" json:"scope_id,omitempty"`
	ChainRule       bool               `gorm:"not null;default:false" json:"chain_rule"`

	// Legacy scalar columns retained nullable for migration and import compatibility only.
	TargetProvider        *string `gorm:"type:varchar(100)" json:"target_provider,omitempty"`
	TargetModel           *string `gorm:"type:varchar(255)" json:"target_model,omitempty"`
	TargetReasoningEffort *string `gorm:"type:varchar(50)" json:"target_reasoning_effort,omitempty"`
	TargetKeyID           *string `gorm:"type:varchar(255)" json:"target_key_id,omitempty"`

	CreatedAt time.Time `gorm:"index;not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"index;not null" json:"updated_at"`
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

// BeforeSave hook for TableProxyRule to serialize JSON fields and clear stale JSON columns.
func (r *TableProxyRule) BeforeSave(tx *gorm.DB) error {
	if len(r.ParsedFallbacks) > 0 {
		data, err := sonic.Marshal(r.ParsedFallbacks)
		if err != nil {
			return err
		}
		r.Fallbacks = bifrost.Ptr(string(data))
	} else {
		r.Fallbacks = nil
	}
	if r.ParsedQuery != nil {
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

// AfterFind hook for TableProxyRule to deserialize JSON fields.
func (r *TableProxyRule) AfterFind(tx *gorm.DB) error {
	if r.Fallbacks != nil && strings.TrimSpace(*r.Fallbacks) != "" {
		if err := sonic.Unmarshal([]byte(*r.Fallbacks), &r.ParsedFallbacks); err != nil {
			return err
		}
	}
	if r.Query != nil && strings.TrimSpace(*r.Query) != "" {
		if err := sonic.Unmarshal([]byte(*r.Query), &r.ParsedQuery); err != nil {
			return err
		}
	}
	return nil
}

func trimOptionalStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*v)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// NormalizeLegacyProxyRule populates Targets[0] from legacy scalar target_* fields when Targets is
// empty and defaults empty Strategy/Scope to "weighted"/"global".
func NormalizeLegacyProxyRule(r *TableProxyRule) {
	if r == nil {
		return
	}
	if strings.TrimSpace(r.Strategy) == "" {
		r.Strategy = "weighted"
	}
	if strings.TrimSpace(r.Scope) == "" {
		r.Scope = "global"
	}
	if r.Scope == "global" {
		r.ScopeID = nil
	}
	if len(r.Targets) == 0 && r.TargetProvider != nil && strings.TrimSpace(*r.TargetProvider) != "" {
		r.Targets = []TableProxyTarget{{
			RuleID:          r.ID,
			Provider:        trimOptionalStringPtr(r.TargetProvider),
			Model:           trimOptionalStringPtr(r.TargetModel),
			KeyID:           trimOptionalStringPtr(r.TargetKeyID),
			ReasoningEffort: trimOptionalStringPtr(r.TargetReasoningEffort),
			Weight:          1.0,
		}}
	}
}

// NormalizeProxyTargetModels expands group_adaptive Models[] entries into concrete TableProxyTarget
// rows with sequential priority ranks while preserving shared fields including ReasoningEffort.
func NormalizeProxyTargetModels(targets []TableProxyTarget) []TableProxyTarget {
	result := make([]TableProxyTarget, 0, len(targets))
	for _, t := range targets {
		if len(t.Models) > 1 {
			for i, m := range t.Models {
				mCopy := strings.TrimSpace(m.Model)
				prio := m.Priority
				if prio <= 0 {
					prio = i + 1
				}
				result = append(result, TableProxyTarget{
					RuleID:          t.RuleID,
					Provider:        t.Provider,
					Model:           &mCopy,
					KeyID:           t.KeyID,
					ProviderKeyName: t.ProviderKeyName,
					Weight:          t.Weight,
					Priority:        &prio,
					TTFTTimeoutMs:   t.TTFTTimeoutMs,
					ReasoningEffort: t.ReasoningEffort,
				})
			}
		} else if len(t.Models) == 1 {
			mCopy := strings.TrimSpace(t.Models[0].Model)
			prio := t.Models[0].Priority
			if prio <= 0 {
				prio = 1
				if t.Priority != nil {
					prio = *t.Priority
				}
			}
			result = append(result, TableProxyTarget{
				RuleID:          t.RuleID,
				Provider:        t.Provider,
				Model:           &mCopy,
				KeyID:           t.KeyID,
				ProviderKeyName: t.ProviderKeyName,
				Weight:          t.Weight,
				Priority:        &prio,
				TTFTTimeoutMs:   t.TTFTTimeoutMs,
				ReasoningEffort: t.ReasoningEffort,
			})
		} else {
			result = append(result, t)
		}
	}
	return result
}
