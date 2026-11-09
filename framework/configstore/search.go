package configstore

import (
	"context"
	"errors"
	"fmt"

	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/configstore/tables"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SearchStore is an optional interface implemented by RDBConfigStore for persisting
// search providers and search routing rules.
type SearchStore interface {
	ListSearchProviders(ctx context.Context) ([]*schemas.SearchProviderConfig, error)
	GetSearchProvider(ctx context.Context, name string) (*schemas.SearchProviderConfig, error)
	CreateSearchProvider(ctx context.Context, cfg *schemas.SearchProviderConfig) error
	UpdateSearchProvider(ctx context.Context, cfg *schemas.SearchProviderConfig) error
	DeleteSearchProvider(ctx context.Context, name string) error

	ListSearchRoutingRules(ctx context.Context) ([]schemas.SearchRoutingRule, error)
	GetSearchRoutingRule(ctx context.Context, id string) (*schemas.SearchRoutingRule, error)
	CreateSearchRoutingRule(ctx context.Context, rule *schemas.SearchRoutingRule) error
	UpdateSearchRoutingRule(ctx context.Context, rule *schemas.SearchRoutingRule) error
	DeleteSearchRoutingRule(ctx context.Context, id string) error
}

// ListSearchProviders loads every search provider ordered by creation time and name.
func (s *RDBConfigStore) ListSearchProviders(ctx context.Context) ([]*schemas.SearchProviderConfig, error) {
	var rows []tables.TableSearchProvider
	if err := s.DB().WithContext(ctx).Order("created_at ASC, name ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*schemas.SearchProviderConfig, 0, len(rows))
	for i := range rows {
		cfg, err := rows[i].ToConfig()
		if err != nil {
			return nil, err
		}
		out = append(out, cfg)
	}
	return out, nil
}

// GetSearchProvider loads one search provider by name.
func (s *RDBConfigStore) GetSearchProvider(ctx context.Context, name string) (*schemas.SearchProviderConfig, error) {
	var row tables.TableSearchProvider
	if err := s.DB().WithContext(ctx).First(&row, "name = ?", name).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return row.ToConfig()
}

// CreateSearchProvider persists a new search provider row.
func (s *RDBConfigStore) CreateSearchProvider(ctx context.Context, cfg *schemas.SearchProviderConfig) error {
	row, err := tables.NewTableSearchProvider(cfg)
	if err != nil {
		return err
	}
	return s.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&tables.TableSearchProvider{}).Where("name = ?", cfg.Name).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("%w: %s", ErrAlreadyExists, cfg.Name)
		}
		return tx.Create(row).Error
	})
}

// UpdateSearchProvider updates an existing search provider row.
func (s *RDBConfigStore) UpdateSearchProvider(ctx context.Context, cfg *schemas.SearchProviderConfig) error {
	row, err := tables.NewTableSearchProvider(cfg)
	if err != nil {
		return err
	}
	return s.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing tables.TableSearchProvider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing, "name = ?", cfg.Name).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		row.CreatedAt = existing.CreatedAt
		fields := []string{"description", "type", "service_type", "config_json", "key_secrets_json", "encryption_status", "updated_at"}
		return tx.Model(row).Select(fields).Updates(row).Error
	})
}

// DeleteSearchProvider removes a search provider row by name.
func (s *RDBConfigStore) DeleteSearchProvider(ctx context.Context, name string) error {
	res := s.DB().WithContext(ctx).Where("name = ?", name).Delete(&tables.TableSearchProvider{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// ListSearchRoutingRules loads all search routing rules ordered by priority and creation time.
func (s *RDBConfigStore) ListSearchRoutingRules(ctx context.Context) ([]schemas.SearchRoutingRule, error) {
	var rows []tables.TableSearchRoutingRule
	if err := s.DB().WithContext(ctx).Order("priority ASC, created_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]schemas.SearchRoutingRule, 0, len(rows))
	for i := range rows {
		cfg, err := rows[i].ToConfig()
		if err != nil {
			return nil, err
		}
		out = append(out, *cfg)
	}
	return out, nil
}

// GetSearchRoutingRule loads one search routing rule by ID.
func (s *RDBConfigStore) GetSearchRoutingRule(ctx context.Context, id string) (*schemas.SearchRoutingRule, error) {
	var row tables.TableSearchRoutingRule
	if err := s.DB().WithContext(ctx).First(&row, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return row.ToConfig()
}

// CreateSearchRoutingRule persists a new search routing rule.
func (s *RDBConfigStore) CreateSearchRoutingRule(ctx context.Context, rule *schemas.SearchRoutingRule) error {
	row, err := tables.NewTableSearchRoutingRule(rule)
	if err != nil {
		return err
	}
	return s.DB().WithContext(ctx).Create(row).Error
}

// UpdateSearchRoutingRule updates an existing search routing rule.
func (s *RDBConfigStore) UpdateSearchRoutingRule(ctx context.Context, rule *schemas.SearchRoutingRule) error {
	row, err := tables.NewTableSearchRoutingRule(rule)
	if err != nil {
		return err
	}
	return s.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing tables.TableSearchRoutingRule
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&existing, "id = ?", rule.ID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		row.CreatedAt = existing.CreatedAt
		fields := []string{"name", "description", "enabled", "cel_expression", "strategy", "targets_json", "fallbacks_json", "query_json", "scope", "scope_id", "priority", "updated_at"}
		return tx.Model(row).Select(fields).Updates(row).Error
	})
}

// DeleteSearchRoutingRule removes a search routing rule by ID.
func (s *RDBConfigStore) DeleteSearchRoutingRule(ctx context.Context, id string) error {
	res := s.DB().WithContext(ctx).Where("id = ?", id).Delete(&tables.TableSearchRoutingRule{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
