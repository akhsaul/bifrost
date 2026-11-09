package tables

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/encrypt"
	"gorm.io/gorm"
)

// TableSearchProvider stores one search provider configuration (LLM-backed or external service).
type TableSearchProvider struct {
	Name             string                       `gorm:"primaryKey;type:varchar(64)" json:"name"`
	Description      string                       `gorm:"type:text" json:"description"`
	Type             string                       `gorm:"type:varchar(32);not null" json:"type"`
	ServiceType      string                       `gorm:"type:varchar(32)" json:"service_type"`
	ConfigJSON       string                       `gorm:"column:config_json;type:text;not null" json:"-"`
	KeySecrets       map[string]schemas.SecretVar `gorm:"-" json:"-"`
	KeySecretsJSON   string                       `gorm:"column:key_secrets_json;type:text" json:"-"`
	EncryptionStatus string                       `gorm:"type:varchar(20);default:'plain_text'" json:"-"`
	CreatedAt        time.Time                    `gorm:"index;not null" json:"created_at"`
	UpdatedAt        time.Time                    `gorm:"index;not null" json:"updated_at"`
}

// TableName pins the physical table name for TableSearchProvider.
func (TableSearchProvider) TableName() string { return "config_search_providers" }

// NewTableSearchProvider converts a SearchProviderConfig into its database row representation.
func NewTableSearchProvider(cfg *schemas.SearchProviderConfig) (*TableSearchProvider, error) {
	plain := cfg.Clone()
	secrets := make(map[string]schemas.SecretVar, len(plain.Keys))
	for i := range plain.Keys {
		secrets[plain.Keys[i].ID] = *plain.Keys[i].Value.Clone()
		plain.Keys[i].Value = schemas.SecretVar{}
	}
	configBytes, err := sonic.Marshal(plain)
	if err != nil {
		return nil, fmt.Errorf("marshal search provider config: %w", err)
	}
	return &TableSearchProvider{
		Name:        cfg.Name,
		Description: cfg.Description,
		Type:        string(cfg.Type),
		ServiceType: string(cfg.ServiceType),
		ConfigJSON:  string(configBytes),
		KeySecrets:  secrets,
		CreatedAt:   cfg.CreatedAt,
		UpdatedAt:   cfg.UpdatedAt,
	}, nil
}

// ToConfig reconstructs the SearchProviderConfig from the stored row.
func (t *TableSearchProvider) ToConfig() (*schemas.SearchProviderConfig, error) {
	var cfg schemas.SearchProviderConfig
	if err := sonic.Unmarshal([]byte(t.ConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("search provider %s: decode config: %w", t.Name, err)
	}
	cfg.Name = t.Name
	cfg.Description = t.Description
	cfg.Type = schemas.SearchProviderType(t.Type)
	cfg.ServiceType = schemas.SearchServiceType(t.ServiceType)
	cfg.CreatedAt = t.CreatedAt
	cfg.UpdatedAt = t.UpdatedAt
	for i := range cfg.Keys {
		if sec, ok := t.KeySecrets[cfg.Keys[i].ID]; ok {
			cfg.Keys[i].Value = *sec.Clone()
		}
	}
	return &cfg, nil
}

// BeforeSave encrypts key secrets when encryption is enabled and serializes KeySecretsJSON.
func (t *TableSearchProvider) BeforeSave(*gorm.DB) error {
	encrypting := encrypt.IsEnabled()
	secrets := make(map[string]string, len(t.KeySecrets))
	for id, v := range t.KeySecrets {
		v := *v.Clone()
		if encrypting {
			if err := encryptSecretVar(&v); err != nil {
				return fmt.Errorf("encrypt search key %s: %w", id, err)
			}
		}
		secrets[id] = schemas.SecretVarAsString(&v)
	}
	data, err := sonic.Marshal(secrets)
	if err != nil {
		return fmt.Errorf("marshal search key secrets: %w", err)
	}
	t.KeySecretsJSON = string(data)
	if encrypting {
		t.EncryptionStatus = EncryptionStatusEncrypted
	}
	return nil
}

// AfterSave restores plaintext on the in-memory row.
func (t *TableSearchProvider) AfterSave(tx *gorm.DB) error {
	return t.AfterFind(tx)
}

// AfterFind deserializes and decrypts KeySecretsJSON.
func (t *TableSearchProvider) AfterFind(*gorm.DB) error {
	encrypted := t.EncryptionStatus == EncryptionStatusEncrypted
	t.KeySecrets = nil
	if t.KeySecretsJSON != "" && t.KeySecretsJSON != "{}" {
		var raw map[string]json.RawMessage
		if err := sonic.Unmarshal([]byte(t.KeySecretsJSON), &raw); err != nil {
			return fmt.Errorf("decode search key secrets: %w", err)
		}
		secrets := make(map[string]schemas.SecretVar, len(raw))
		for id, entry := range raw {
			var v schemas.SecretVar
			if len(entry) > 0 && entry[0] == '"' {
				var stored string
				if err := sonic.Unmarshal(entry, &stored); err != nil {
					return fmt.Errorf("decode search key %s: %w", id, err)
				}
				v = *schemas.NewSecretVar(stored)
			} else if err := sonic.Unmarshal(entry, &v); err != nil {
				return fmt.Errorf("decode search key %s: %w", id, err)
			}
			if encrypted {
				if err := decryptSecretVar(&v); err != nil {
					return fmt.Errorf("decrypt search key %s: %w", id, err)
				}
			}
			secrets[id] = v
		}
		t.KeySecrets = secrets
	}
	return nil
}

// TableSearchRoutingRule stores one search routing rule in the database.
type TableSearchRoutingRule struct {
	ID            string    `gorm:"primaryKey;type:varchar(255)" json:"id"`
	Name          string    `gorm:"type:varchar(255);not null;uniqueIndex:idx_search_routing_rule_scope_name" json:"name"`
	Description   string    `gorm:"type:text" json:"description"`
	Enabled       bool      `gorm:"not null;default:true" json:"enabled"`
	CelExpression string    `gorm:"type:text;not null" json:"cel_expression"`
	Strategy      string    `gorm:"type:varchar(50);not null;default:'priority'" json:"strategy"`
	TargetsJSON   string    `gorm:"column:targets_json;type:text;not null" json:"-"`
	FallbacksJSON string    `gorm:"column:fallbacks_json;type:text" json:"-"`
	QueryJSON     string    `gorm:"column:query_json;type:text" json:"-"`
	Scope         string    `gorm:"type:varchar(50);not null;uniqueIndex:idx_search_routing_rule_scope_name" json:"scope"`
	ScopeID       *string   `gorm:"type:varchar(255);uniqueIndex:idx_search_routing_rule_scope_name" json:"scope_id"`
	Priority      int       `gorm:"type:int;not null;default:0;index" json:"priority"`
	CreatedAt     time.Time `gorm:"index;not null" json:"created_at"`
	UpdatedAt     time.Time `gorm:"index;not null" json:"updated_at"`
}

// TableName pins the physical table name for TableSearchRoutingRule.
func (TableSearchRoutingRule) TableName() string { return "search_routing_rules" }

// NewTableSearchRoutingRule converts a SearchRoutingRule into its database row representation.
func NewTableSearchRoutingRule(rule *schemas.SearchRoutingRule) (*TableSearchRoutingRule, error) {
	targetsBytes, err := sonic.Marshal(rule.Targets)
	if err != nil {
		return nil, fmt.Errorf("marshal search routing targets: %w", err)
	}
	var fallbacksStr string
	if len(rule.Fallbacks) > 0 {
		fbBytes, err := sonic.Marshal(rule.Fallbacks)
		if err != nil {
			return nil, fmt.Errorf("marshal search routing fallbacks: %w", err)
		}
		fallbacksStr = string(fbBytes)
	}
	var queryStr string
	if len(rule.Query) > 0 {
		qBytes, err := sonic.Marshal(rule.Query)
		if err != nil {
			return nil, fmt.Errorf("marshal search routing query: %w", err)
		}
		queryStr = string(qBytes)
	}
	return &TableSearchRoutingRule{
		ID:            rule.ID,
		Name:          rule.Name,
		Description:   rule.Description,
		Enabled:       rule.Enabled,
		CelExpression: rule.CelExpression,
		Strategy:      rule.Strategy,
		TargetsJSON:   string(targetsBytes),
		FallbacksJSON: fallbacksStr,
		QueryJSON:     queryStr,
		Scope:         rule.Scope,
		ScopeID:       rule.ScopeID,
		Priority:      rule.Priority,
		CreatedAt:     rule.CreatedAt,
		UpdatedAt:     rule.UpdatedAt,
	}, nil
}

// ToConfig reconstructs a SearchRoutingRule from the database row.
func (r *TableSearchRoutingRule) ToConfig() (*schemas.SearchRoutingRule, error) {
	out := &schemas.SearchRoutingRule{
		ID:            r.ID,
		Name:          r.Name,
		Description:   r.Description,
		Enabled:       r.Enabled,
		CelExpression: r.CelExpression,
		Strategy:      r.Strategy,
		Scope:         r.Scope,
		ScopeID:       r.ScopeID,
		Priority:      r.Priority,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
	if strings.TrimSpace(r.TargetsJSON) != "" {
		if err := sonic.Unmarshal([]byte(r.TargetsJSON), &out.Targets); err != nil {
			return nil, fmt.Errorf("search routing rule %s: decode targets: %w", r.ID, err)
		}
	}
	if strings.TrimSpace(r.FallbacksJSON) != "" {
		if err := sonic.Unmarshal([]byte(r.FallbacksJSON), &out.Fallbacks); err != nil {
			return nil, fmt.Errorf("search routing rule %s: decode fallbacks: %w", r.ID, err)
		}
	}
	if strings.TrimSpace(r.QueryJSON) != "" {
		if err := sonic.Unmarshal([]byte(r.QueryJSON), &out.Query); err != nil {
			return nil, fmt.Errorf("search routing rule %s: decode query: %w", r.ID, err)
		}
	}
	return out, nil
}
