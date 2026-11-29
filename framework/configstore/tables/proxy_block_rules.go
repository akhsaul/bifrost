package tables

import (
	"fmt"
	"net"
	"strings"
	"time"
)

// Proxy block rule action constants.
const (
	ProxyBlockAction403          = "block_403"
	ProxyBlockActionSilent200    = "silent_200"
	ProxyBlockActionSilent204    = "silent_204"
	ProxyBlockActionRefuseTunnel = "refuse_tunnel"
)

// TableProxyBlockRule stores an endpoint/domain block rule evaluated before proxy routing,
// passthrough forwarding, or forward-proxy dialing.
type TableProxyBlockRule struct {
	ID           string    `gorm:"primaryKey;type:varchar(255)" json:"id"`
	Name         string    `gorm:"type:varchar(255);not null;uniqueIndex:idx_proxy_block_rule_name" json:"name"`
	Description  string    `gorm:"type:text" json:"description,omitempty"`
	Enabled      *bool     `gorm:"not null;default:true" json:"enabled"`
	Priority     int       `gorm:"type:int;not null;default:0;index" json:"priority"`
	TargetDomain string    `gorm:"type:varchar(255);index" json:"target_domain"`
	EndpointPath string    `gorm:"type:varchar(1024)" json:"endpoint_path"`
	HTTPMethod   string    `gorm:"type:varchar(16)" json:"http_method"`
	Action       string    `gorm:"type:varchar(32);not null;default:'block_403'" json:"action"`
	ResponseBody *string   `gorm:"type:text" json:"response_body,omitempty"`
	CreatedAt    time.Time `gorm:"index;not null" json:"created_at"`
	UpdatedAt    time.Time `gorm:"index;not null" json:"updated_at"`
}

// TableName returns the table name for TableProxyBlockRule.
func (TableProxyBlockRule) TableName() string { return "proxy_block_rules" }

// EnabledValue returns whether the rule is enabled, treating nil as true.
func (r *TableProxyBlockRule) EnabledValue() bool {
	if r == nil {
		return false
	}
	if r.Enabled == nil {
		return true
	}
	return *r.Enabled
}

var allowedProxyBlockHTTPMethods = map[string]struct{}{
	"GET":     {},
	"POST":    {},
	"PUT":     {},
	"DELETE":  {},
	"PATCH":   {},
	"HEAD":    {},
	"OPTIONS": {},
	"CONNECT": {},
}

var allowedProxyBlockActions = map[string]struct{}{
	ProxyBlockAction403:          {},
	ProxyBlockActionSilent200:    {},
	ProxyBlockActionSilent204:    {},
	ProxyBlockActionRefuseTunnel: {},
}

// NormalizeAndValidateProxyBlockRule normalizes fields and enforces validation rules per data-model.md.
func NormalizeAndValidateProxyBlockRule(r *TableProxyBlockRule) error {
	if r == nil {
		return fmt.Errorf("proxy block rule is required")
	}
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" {
		return fmt.Errorf("name field is required")
	}
	r.Description = strings.TrimSpace(r.Description)
	r.TargetDomain = strings.ToLower(strings.TrimSpace(r.TargetDomain))
	r.EndpointPath = strings.TrimSpace(r.EndpointPath)
	r.HTTPMethod = strings.ToUpper(strings.TrimSpace(r.HTTPMethod))
	r.Action = strings.TrimSpace(r.Action)
	if r.Action == "" {
		r.Action = ProxyBlockAction403
	}

	if r.Priority < 0 {
		return fmt.Errorf("priority must be >= 0")
	}
	if r.TargetDomain == "" && r.EndpointPath == "" {
		return fmt.Errorf("at least one of target_domain or endpoint_path is required")
	}

	if r.TargetDomain != "" {
		if err := validateProxyBlockDomain(r.TargetDomain); err != nil {
			return err
		}
	}

	if r.EndpointPath != "" {
		if strings.Contains(r.EndpointPath, "?") {
			return fmt.Errorf("endpoint_path must not contain query string '?'")
		}
		if strings.Contains(r.EndpointPath, "..") {
			return fmt.Errorf("endpoint_path must not contain '..' traversal segments")
		}
		if strings.HasPrefix(r.EndpointPath, "*") {
			r.EndpointPath = "/" + r.EndpointPath
		}
		if !strings.HasPrefix(r.EndpointPath, "/") {
			return fmt.Errorf("endpoint_path must start with '/'")
		}
	}

	if r.HTTPMethod != "" {
		if _, ok := allowedProxyBlockHTTPMethods[r.HTTPMethod]; !ok {
			return fmt.Errorf("invalid http_method %q", r.HTTPMethod)
		}
	}

	if _, ok := allowedProxyBlockActions[r.Action]; !ok {
		return fmt.Errorf("invalid action %q: must be one of block_403, silent_200, silent_204, refuse_tunnel", r.Action)
	}

	if r.Action == ProxyBlockActionSilent204 || r.Action == ProxyBlockActionRefuseTunnel {
		r.ResponseBody = nil
	}
	return nil
}

func validateProxyBlockDomain(domain string) error {
	if strings.ContainsAny(domain, " \t\r\n/") || strings.Contains(domain, "://") {
		return fmt.Errorf("invalid target_domain %q: must be a hostname without scheme or path", domain)
	}
	if domain == "*" || domain == "*." {
		return fmt.Errorf("invalid target_domain %q: bare wildcard is not allowed", domain)
	}
	host := domain
	if h, port, err := net.SplitHostPort(domain); err == nil {
		if h == "" || port == "" {
			return fmt.Errorf("invalid target_domain %q", domain)
		}
		host = h
	}
	if strings.HasPrefix(host, "*.") {
		rest := strings.TrimPrefix(host, "*.")
		if rest == "" || strings.Contains(rest, "*") {
			return fmt.Errorf("invalid wildcard target_domain %q", domain)
		}
		return nil
	}
	if strings.Contains(host, "*") {
		return fmt.Errorf("invalid target_domain %q: wildcard is only supported as a leading '*.' subdomain", domain)
	}
	return nil
}
