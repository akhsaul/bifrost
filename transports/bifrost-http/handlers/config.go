package handlers

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fasthttp/router"
	bifrost "github.com/maximhq/bifrost/core"
	"github.com/maximhq/bifrost/core/network"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework"
	"github.com/maximhq/bifrost/framework/configstore"
	configstoreTables "github.com/maximhq/bifrost/framework/configstore/tables"
	"github.com/maximhq/bifrost/framework/encrypt"
	"github.com/maximhq/bifrost/framework/logstore"
	"github.com/maximhq/bifrost/framework/modelcatalog"
	"github.com/maximhq/bifrost/framework/objectstore"
	"github.com/maximhq/bifrost/framework/vault"
	"github.com/maximhq/bifrost/framework/vectorstore"
	"github.com/maximhq/bifrost/plugins/compat"
	"github.com/maximhq/bifrost/transports/v2/bifrost-http/lib"
	"github.com/valyala/fasthttp"
)

// securityHeaders is the list of headers that cannot be configured in allowlist/denylist
// These headers are always blocked for security reasons regardless of user configuration
var securityHeaders = []string{
	"authorization",
	"proxy-authorization",
	"cookie",
	"host",
	"content-length",
	"connection",
	"transfer-encoding",
	"x-api-key",
	"x-goog-api-key",
	"xi-api-key",
	"x-bf-api-key",
	"x-bf-vk",
}

func getPasswordPolicyFailures(password string) []string {
	failures := make([]string, 0, 5)
	hasUppercase := false
	hasLowercase := false
	hasDigit := false
	hasSpecial := false

	for i := 0; i < len(password); i++ {
		char := password[i]
		switch {
		case char >= 'A' && char <= 'Z':
			hasUppercase = true
		case char >= 'a' && char <= 'z':
			hasLowercase = true
		case char >= '0' && char <= '9':
			hasDigit = true
		default:
			hasSpecial = true
		}
	}

	if len(password) < 12 {
		failures = append(failures, "at least 12 characters")
	}
	if !hasUppercase {
		failures = append(failures, "one uppercase letter")
	}
	if !hasLowercase {
		failures = append(failures, "one lowercase letter")
	}
	if !hasDigit {
		failures = append(failures, "one number")
	}
	if !hasSpecial {
		failures = append(failures, "one special character")
	}

	return failures
}

// ConfigManager is the interface for the config manager
type ConfigManager interface {
	UpdateAuthConfig(ctx context.Context, authConfig *configstore.AuthConfig) error
	// ValidateSetupToken checks the one-time bootstrap token required to create the
	// first admin account. Returns true once an admin account already exists.
	ValidateSetupToken(token string) bool
	// ValidateConfiguredSetupToken checks a token against the operator-configured setup
	// token regardless of whether an admin account exists; false when none is configured.
	ValidateConfiguredSetupToken(token string) bool
	ReloadClientConfigFromConfigStore(ctx context.Context) error
	UpdateSyncConfig(ctx context.Context) error
	ForceReloadPricing(ctx context.Context) error
	RebuildPricing(ctx context.Context) error
	UpdateDropExcessRequests(ctx context.Context, value bool)
	UpdateMCPToolManagerConfig(ctx context.Context, maxAgentDepth int, toolExecutionTimeoutInSeconds int, codeModeBindingLevel string, disableAutoToolInject bool, maxInstructionsPerClient int, maxInstructionsTotal int, codeModeLimits *schemas.MCPCodeModeLimits) error
	ReloadPlugin(ctx context.Context, name string, path *string, pluginConfig any, placement *schemas.PluginPlacement, order *int) error
	RemovePlugin(ctx context.Context, name string) error
	ReloadProxyConfig(ctx context.Context, config *configstoreTables.GlobalProxyConfig) error
	ReloadHeaderFilterConfig(ctx context.Context, config *configstoreTables.GlobalHeaderFilterConfig) error
}

// ConfigHandler manages runtime configuration updates for Bifrost.
// It provides endpoints to update and retrieve settings persisted via the ConfigStore backed by sql database.
type ConfigHandler struct {
	store         *lib.Config
	configManager ConfigManager
	saveMu        sync.Mutex // Serializes updateConfig from snapshot through publication
}

// NewConfigHandler creates a new handler for configuration management.
// It requires the Bifrost client, a logger, and the config store.
func NewConfigHandler(configManager ConfigManager, store *lib.Config) *ConfigHandler {
	return &ConfigHandler{
		configManager: configManager,
		store:         store,
	}
}

// RegisterRoutes registers the configuration-related routes.
// It adds the `PUT /api/config` endpoint.
func (h *ConfigHandler) RegisterRoutes(r *router.Router, middlewares ...schemas.BifrostHTTPMiddleware) {
	r.GET("/api/config", lib.ChainMiddlewares(h.getConfig, middlewares...))
	r.GET("/api/config/export", lib.ChainMiddlewares(h.exportConfig, middlewares...))
	r.PUT("/api/config", lib.ChainMiddlewares(h.updateConfig, middlewares...))
	r.POST("/api/config/metadata", lib.ChainMiddlewares(h.updateMetadata, middlewares...))
	r.GET("/api/version", lib.ChainMiddlewares(h.getVersion, middlewares...))
	r.GET("/api/proxy-config", lib.ChainMiddlewares(h.getProxyConfig, middlewares...))
	r.PUT("/api/proxy-config", lib.ChainMiddlewares(h.updateProxyConfig, middlewares...))
	r.POST("/api/pricing/force-sync", lib.ChainMiddlewares(h.forceSyncPricing, middlewares...))
	r.POST("/api/pricing/rebuild", lib.ChainMiddlewares(h.rebuildPricing, middlewares...))
}

// getVersion handles GET /api/version - Get the current version
func (h *ConfigHandler) getVersion(ctx *fasthttp.RequestCtx) {
	SendJSON(ctx, version)
}

// getConfig handles GET /config - Get the current configuration
func (h *ConfigHandler) getConfig(ctx *fasthttp.RequestCtx) {
	mapConfig := make(map[string]any)

	if query := string(ctx.QueryArgs().Peek("from_db")); query == "true" {
		if h.store.ConfigStore == nil {
			SendError(ctx, fasthttp.StatusServiceUnavailable, "config store not available")
			return
		}
		cc, err := h.store.ConfigStore.GetClientConfig(ctx)
		if err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError,
				fmt.Sprintf("failed to fetch config from db: %v", err))
			return
		}
		if cc != nil {
			mapConfig["client_config"] = cc.Redacted()
		}
		// Fetching framework config
		fc, err := h.store.ConfigStore.GetFrameworkConfig(ctx)
		if err != nil {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to fetch framework config from db: %v", err))
			return
		}
		normalizedFrameworkConfig, _, _ := lib.ResolveFrameworkPricingConfig(fc, nil)
		mapConfig["framework_config"] = *normalizedFrameworkConfig
	} else {
		mapConfig["client_config"] = h.store.ClientConfig.Redacted()
		// Snapshot under the read lock; updateConfig swaps this pointer from
		// another request goroutine.
		h.store.Mu.RLock()
		storedFrameworkConfig := h.store.FrameworkConfig
		h.store.Mu.RUnlock()
		normalizedFrameworkConfig, _, _ := lib.ResolveFrameworkPricingConfig(nil, storedFrameworkConfig)
		mapConfig["framework_config"] = *normalizedFrameworkConfig
	}
	if h.store.ConfigStore != nil {
		// Fetching governance config
		authConfig, err := h.store.ConfigStore.GetAuthConfig(ctx)
		if err != nil {
			logger.Warn("failed to get auth config from store: %v", err)
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get auth config from store: %v", err))
			return
		}
		// Getting username and password from auth config
		// This username password is for the dashboard authentication
		if authConfig != nil {
			// For password, return SecretVar structure with redacted value
			// If from env, preserve env_var reference but clear value
			// If not from env, show <redacted> as the value
			var passwordSecretVar *schemas.SecretVar
			if authConfig.AdminPassword != nil && authConfig.AdminPassword.IsFromSecret() {
				passwordSecretVar = authConfig.AdminPassword.FullyRedacted()
			} else {
				passwordSecretVar = &schemas.SecretVar{
					Val: "<redacted>",
				}
			}
			mapConfig["auth_config"] = map[string]any{
				"admin_username": authConfig.AdminUserName,
				"admin_password": passwordSecretVar,
				"is_enabled":     authConfig.IsEnabled,
			}
		}
		// When authConfig is nil, no admin account has been created yet: leave
		// auth_config unset (rather than a placeholder object) so the UI's
		// isFirstTimeSetup check (!bifrostConfig?.auth_config) can tell "no admin
		// configured yet" apart from "admin configured with empty fields" and show
		// the setup-token field / include setup_token in the create request.
	} else {
		mapConfig["auth_config"] = map[string]any{
			"admin_username": &schemas.SecretVar{},
			"admin_password": &schemas.SecretVar{},
			"is_enabled":     false,
		}
	}
	mapConfig["is_db_connected"] = h.store.ConfigStore != nil
	if h.store.EnvLabel != "" {
		mapConfig["env_label"] = h.store.EnvLabel
	}
	mapConfig["disable_onboarding"] = h.store.DisableOnboarding
	if h.store.ServerConfig != nil && h.store.ServerConfig.A2AGRPCBaseDomain != "" && h.store.ServerConfig.A2AGRPCPort > 0 {
		mapConfig["agent_gateway"] = map[string]any{
			"grpc_base_domain": h.store.ServerConfig.A2AGRPCBaseDomain,
			"grpc_port":        h.store.ServerConfig.A2AGRPCPort,
		}
	}
	mapConfig["is_git_available"] = CheckGitAvailability()
	mapConfig["skills_marketplace_base_url"] = h.store.GetSkillsExternalClientURL()
	mapConfig["is_cache_connected"] = h.store.VectorStore != nil
	mapConfig["is_logs_connected"] = h.store.LogsStore != nil
	mapConfig["is_object_storage_connected"] = h.store.LogsStoreConfig != nil && h.store.LogsStoreConfig.ObjectStorage != nil
	mapConfig["object_storage_tag_catalog"] = logstore.ObjectStorageTagCatalog()
	// Fetching proxy config
	if h.store.ConfigStore != nil {
		proxyConfig, err := h.store.ConfigStore.GetProxyConfig(ctx)
		if err != nil {
			logger.Warn("failed to get proxy config from store: %v", err)
		} else if proxyConfig != nil {
			// Redact password if present
			if proxyConfig.Password != "" {
				proxyConfig.Password = "<redacted>"
			}
			proxyConfig.URL = lib.RedactProxyURLPassword(proxyConfig.URL)
			mapConfig["proxy_config"] = proxyConfig
		}
		// Fetching restart required config
		restartConfig, err := h.store.ConfigStore.GetRestartRequiredConfig(ctx)
		if err != nil {
			logger.Warn("failed to get restart required config from store: %v", err)
		} else if restartConfig != nil {
			mapConfig["restart_required"] = restartConfig
		}
		// Fetching UI/admin metadata blob (onboarding_dismissed, etc.).
		// This is a free-form key/value store that bypasses config.json sync.
		if metadata, err := h.store.ConfigStore.GetClientMetadata(ctx); err != nil {
			if !errors.Is(err, configstore.ErrNotFound) {
				logger.Warn("failed to get client metadata from store: %v", err)
			}
		} else if len(metadata) > 0 {
			mapConfig["metadata"] = metadata
		}
	}
	SendJSON(ctx, mapConfig)
}

// exportConfig handles GET /api/config/export - Get the complete exportable configuration conforming to https://www.getbifrost.ai/schema
func (h *ConfigHandler) exportConfig(ctx *fasthttp.RequestCtx) {
	exportMap := make(map[string]any)
	exportMap["$schema"] = "https://www.getbifrost.ai/schema"
	exportMap["version"] = 2
	exportMap["source_of_truth"] = "split"

	// Server config
	readBufferSize := 65536
	if h.store.ServerConfig != nil && h.store.ServerConfig.ReadBufferSize > 0 {
		readBufferSize = h.store.ServerConfig.ReadBufferSize
	}
	exportMap["server"] = map[string]any{
		"read_buffer_size": readBufferSize,
	}

	if h.store.EnvLabel != "" {
		exportMap["env_label"] = h.store.EnvLabel
	}

	// Client config
	var clientCfg *configstore.ClientConfig
	if h.store.ConfigStore != nil {
		if cc, err := h.store.ConfigStore.GetClientConfig(ctx); err == nil && cc != nil {
			clientCfg = cc
		}
	}
	if clientCfg == nil {
		clientCfg = h.store.ClientConfig
	}
	if clientCfg != nil {
		exportMap["client"] = formatExportClientConfig(clientCfg.Redacted())
	}

	// Providers
	var providersConfig map[schemas.ModelProvider]configstore.ProviderConfig
	if h.store.ConfigStore != nil {
		if pConfigs, err := h.store.ConfigStore.GetProvidersConfig(ctx); err == nil && len(pConfigs) > 0 {
			providersConfig = pConfigs
		}
	}
	if providersConfig == nil {
		h.store.Mu.RLock()
		if len(h.store.Providers) > 0 {
			providersConfig = make(map[schemas.ModelProvider]configstore.ProviderConfig, len(h.store.Providers))
			for k, v := range h.store.Providers {
				providersConfig[k] = v
			}
		}
		h.store.Mu.RUnlock()
	}
	if len(providersConfig) > 0 {
		formattedProviders := make(map[string]any)
		for pName, pCfg := range providersConfig {
			redacted := pCfg.Redacted()
			formattedProviders[string(pName)] = formatExportProviderConfig(pName, redacted)
		}
		exportMap["providers"] = formattedProviders
	}

	// Framework
	var frameworkCfg any
	if h.store.ConfigStore != nil {
		if fc, err := h.store.ConfigStore.GetFrameworkConfig(ctx); err == nil && fc != nil {
			normalized, _, _ := lib.ResolveFrameworkPricingConfig(fc, nil)
			frameworkCfg = normalized
		}
	}
	if frameworkCfg == nil {
		h.store.Mu.RLock()
		storedFC := h.store.FrameworkConfig
		h.store.Mu.RUnlock()
		normalized, _, _ := lib.ResolveFrameworkPricingConfig(nil, storedFC)
		frameworkCfg = normalized
	}
	if frameworkCfg != nil {
		if fc, ok := frameworkCfg.(*configstoreTables.TableFrameworkConfig); ok && fc != nil {
			exportMap["framework"] = formatExportFrameworkConfig(fc)
		}
	}

	// MCP
	var mcpCfg *schemas.MCPConfig
	if h.store.ConfigStore != nil {
		if m, err := h.store.ConfigStore.GetMCPConfig(ctx); err == nil && m != nil {
			mcpCfg = m
		}
	}
	if mcpCfg == nil {
		mcpCfg = h.store.MCPConfig
	}
	if mcpCfg != nil && (len(mcpCfg.ClientConfigs) > 0 || mcpCfg.ToolManagerConfig != nil) {
		exportMap["mcp"] = formatExportMCPConfig(mcpCfg)
	}

	// Governance
	var govCfg *configstore.GovernanceConfig
	if h.store.ConfigStore != nil {
		if g, err := h.store.ConfigStore.GetGovernanceConfig(ctx); err == nil && g != nil {
			govCfg = g
		}
	}
	if govCfg == nil {
		govCfg = h.store.GovernanceConfig
	}
	if govCfg != nil {
		formattedGov := formatExportGovernanceConfig(govCfg)
		if len(formattedGov) > 0 {
			exportMap["governance"] = formattedGov
		}
	}

	// Plugins
	var pluginConfigs []*schemas.PluginConfig
	if h.store.ConfigStore != nil {
		if plugins, err := h.store.ConfigStore.GetPlugins(ctx); err == nil && len(plugins) > 0 {
			for _, p := range plugins {
				var cfg any
				if p.ConfigJSON != "" && p.ConfigJSON != "{}" {
					_ = json.Unmarshal([]byte(p.ConfigJSON), &cfg)
				}
				pluginConfigs = append(pluginConfigs, &schemas.PluginConfig{
					Name:      p.Name,
					Enabled:   p.Enabled,
					Path:      p.Path,
					Config:    cfg,
					Placement: p.Placement,
					Order:     p.Order,
				})
			}
		}
	}
	if len(pluginConfigs) == 0 && len(h.store.PluginConfigs) > 0 {
		pluginConfigs = h.store.PluginConfigs
	}
	if len(pluginConfigs) > 0 {
		exportMap["plugins"] = pluginConfigs
	}

	// Storage configs. config_store comes from the preserved boot-time config
	// (the DB cannot describe its own connection); vector/logs stores prefer
	// the DB row with the boot-time file config as fallback.
	if h.store.ConfigStoreConfig != nil {
		exportMap["config_store"] = formatExportConfigStoreConfig(h.store.ConfigStoreConfig)
	} else if h.store.ConfigStore != nil {
		exportMap["config_store"] = map[string]any{
			"enabled": true,
		}
	} else {
		exportMap["config_store"] = map[string]any{
			"enabled": false,
		}
	}
	var vs *vectorstore.Config
	if h.store.ConfigStore != nil {
		if cfg, err := h.store.ConfigStore.GetVectorStoreConfig(ctx); err == nil && cfg != nil {
			vs = cfg
		}
	}
	if vs == nil {
		vs = h.store.VectorStoreConfig
	}
	if vs != nil {
		if formatted := formatExportVectorStoreConfig(vs); formatted != nil {
			exportMap["vector_store"] = formatted
		}
	}
	var ls *logstore.Config
	if h.store.ConfigStore != nil {
		if cfg, err := h.store.ConfigStore.GetLogsStoreConfig(ctx); err == nil && cfg != nil {
			ls = cfg
		}
	}
	if ls == nil {
		ls = h.store.LogsStoreConfig
	}
	if ls != nil {
		if formatted := formatExportLogsStoreConfig(ls); formatted != nil {
			exportMap["logs_store"] = formatted
		}
	}

	stripExportConfigHash(exportMap)
	SendJSON(ctx, exportMap)
}

// exportConfigSecretString renders a SecretVar as the string form config.json
// accepts: the secret reference ("env.FOO"/"vault.path") when one exists,
// otherwise the literal value. An empty result means "unset" and is omitted.
func exportConfigSecretString(sv *schemas.SecretVar) string {
	if sv == nil {
		return ""
	}
	if sv.IsFromSecret() {
		if ref := sv.GetRawRef(); ref != "" {
			return ref
		}
		if sv.Val != "" {
			if sv.IsRedacted() {
				return "<redacted>"
			}
			return sv.Val
		}
		return ""
	}
	if sv.Val == "" {
		return ""
	}
	if sv.IsRedacted() {
		return "<redacted>"
	}
	return sv.Val
}

// exportConfigSecretValue renders a *SecretVar into the config.json string
// form, returning (nil, false) when unset so the caller can omit the key.
// A non-nil *SecretVar value always survives redaction as "<redacted>" or a
// resolved literal — never as the {value,ref,type} object form.
func exportConfigSecretValue(sv *schemas.SecretVar) (any, bool) {
	if sv == nil {
		return nil, false
	}
	if s := exportConfigSecretString(sv); s != "" {
		return s, true
	}
	return nil, false
}

// exportConfigSecretStruct renders a SecretVar value (pointer or value) into
// the config.json string form, returning (nil, false) when unset.
func exportConfigSecretStruct(sv schemas.SecretVar) (any, bool) {
	if s := exportConfigSecretString(&sv); s != "" {
		return s, true
	}
	return nil, false
}

// exportConfigDuration renders a schemas.Duration as the Go duration string
// config.json expects (e.g. "5s"), returning "" when unset.
func exportConfigDuration(d schemas.Duration) string {
	if time.Duration(d) == 0 {
		return ""
	}
	return time.Duration(d).String()
}

// formatExportConfigStoreConfig renders the effective config-store connection
// config.json expects: {enabled, type, config: {path | postgres fields}, vault_store?}.
// The DB cannot describe its own connection, so this uses the boot-time config
// preserved on h.store.ConfigStoreConfig (file section or generated default).
func formatExportConfigStoreConfig(c *configstore.Config) map[string]any {
	if c == nil {
		return map[string]any{"enabled": true}
	}
	if !c.Enabled {
		return map[string]any{"enabled": false}
	}
	out := map[string]any{"enabled": c.Enabled}
	if c.Type != "" {
		out["type"] = string(c.Type)
	}
	switch cfg := c.Config.(type) {
	case *configstore.SQLiteConfig:
		if cfg != nil && cfg.Path != "" {
			out["config"] = map[string]any{"path": cfg.Path}
		}
	case configstore.SQLiteConfig:
		if cfg.Path != "" {
			out["config"] = map[string]any{"path": cfg.Path}
		}
	case *configstore.PostgresConfig:
		if cfg != nil {
			if formatted := formatExportPostgresConfig(cfg); len(formatted) > 0 {
				out["config"] = formatted
			}
		}
	case configstore.PostgresConfig:
		if formatted := formatExportPostgresConfig(&cfg); len(formatted) > 0 {
			out["config"] = formatted
		}
	default:
		// Re-marshal unknown shapes so they round-trip as an object rather
		// than being dropped silently. SecretVars inside still serialize as
		// objects here — see formatExportVectorStoreConfig for why that path
		// is handled field-by-field instead.
		if c.Config != nil {
			if raw, err := json.Marshal(c.Config); err == nil && len(raw) > 0 && string(raw) != "null" {
				var decoded any
				if err := json.Unmarshal(raw, &decoded); err == nil {
					if m, ok := decoded.(map[string]any); ok && len(m) > 0 {
						out["config"] = m
					}
				}
			}
		}
	}
	if c.VaultStore != nil && (c.VaultStore.Enabled || c.VaultStore.Type != "" || c.VaultStore.Doppler != nil) {
		out["vault_store"] = formatExportVaultConfig(c.VaultStore)
	}
	return out
}

// formatExportPostgresConfig renders a postgres connection block as string
// fields, matching transports/config.schema.json (host/port/user/db_name as
// strings, password or password_command).
func formatExportPostgresConfig(c *configstore.PostgresConfig) map[string]any {
	if c == nil {
		return nil
	}
	out := make(map[string]any)
	if v, ok := exportConfigSecretValue(c.Host); ok {
		out["host"] = v
	}
	if v, ok := exportConfigSecretValue(c.Port); ok {
		out["port"] = v
	}
	if v, ok := exportConfigSecretValue(c.User); ok {
		out["user"] = v
	}
	if c.PasswordCommand != nil {
		pc := map[string]any{"command": c.PasswordCommand.Command}
		if len(c.PasswordCommand.Args) > 0 {
			pc["args"] = c.PasswordCommand.Args
		}
		if c.PasswordCommand.Timeout != "" {
			pc["timeout"] = c.PasswordCommand.Timeout
		}
		if c.PasswordCommand.CacheTTL != "" {
			pc["cache_ttl"] = c.PasswordCommand.CacheTTL
		}
		out["password_command"] = pc
	} else if v, ok := exportConfigSecretValue(c.Password); ok {
		out["password"] = v
	}
	if v, ok := exportConfigSecretValue(c.DBName); ok {
		out["db_name"] = v
	}
	if v, ok := exportConfigSecretValue(c.SSLMode); ok {
		out["ssl_mode"] = v
	}
	if c.MaxIdleConns > 0 {
		out["max_idle_conns"] = c.MaxIdleConns
	}
	if c.MaxOpenConns > 0 {
		out["max_open_conns"] = c.MaxOpenConns
	}
	if c.ConnMaxLifetime != "" {
		out["conn_max_lifetime"] = c.ConnMaxLifetime
	}
	if c.ConnMaxIdleTime != "" {
		out["conn_max_idle_time"] = c.ConnMaxIdleTime
	}
	// MatView fields are logstore-only; configstore.PostgresConfig has none.
	return out
}

func formatExportVaultConfig(c *vault.Config) map[string]any {
	if c == nil {
		return nil
	}
	out := map[string]any{"enabled": c.Enabled}
	if c.Type != "" {
		out["type"] = string(c.Type)
	}
	if c.Prefix != "" {
		out["prefix"] = c.Prefix
	}
	if c.AccessMode != "" {
		out["access_mode"] = string(c.AccessMode)
	}
	if c.Doppler != nil {
		d := make(map[string]any)
		if v, ok := exportConfigSecretValue(c.Doppler.Token); ok {
			d["token"] = v
		}
		if v, ok := exportConfigSecretValue(c.Doppler.Project); ok {
			d["project"] = v
		}
		if v, ok := exportConfigSecretValue(c.Doppler.Config); ok {
			d["config"] = v
		}
		if v, ok := exportConfigSecretValue(c.Doppler.BaseURL); ok {
			d["base_url"] = v
		}
		if c.Doppler.TimeoutSec > 0 {
			d["timeout_sec"] = c.Doppler.TimeoutSec
		}
		if len(d) > 0 {
			out["doppler"] = d
		}
	}
	if len(c.AWS) > 0 {
		var decoded any
		if err := json.Unmarshal(c.AWS, &decoded); err == nil {
			out["aws"] = decoded
		}
	}
	if len(c.GCP) > 0 {
		var decoded any
		if err := json.Unmarshal(c.GCP, &decoded); err == nil {
			out["gcp"] = decoded
		}
	}
	if len(c.HashiCorp) > 0 {
		var decoded any
		if err := json.Unmarshal(c.HashiCorp, &decoded); err == nil {
			out["hashicorp"] = decoded
		}
	}
	return out
}

// formatExportVectorStoreConfig renders the effective vector-store config as
// {enabled, type, config} with SecretVars flattened to strings. A legacy
// string-valued Config (pre-fix DB rows via the old GetVectorStoreConfig) is
// decoded defensively instead of being emitted as a JSON string.
func formatExportVectorStoreConfig(c *vectorstore.Config) map[string]any {
	if c == nil {
		return nil
	}
	out := map[string]any{"enabled": c.Enabled, "type": string(c.Type)}
	cfg := c.Config
	if s, ok := cfg.(string); ok {
		var decoded any
		if err := json.Unmarshal([]byte(s), &decoded); err == nil {
			cfg = decoded
		} else {
			return out
		}
	}
	switch backend := cfg.(type) {
	case vectorstore.WeaviateConfig:
		out["config"] = formatExportWeaviateConfig(&backend)
	case *vectorstore.WeaviateConfig:
		if backend != nil {
			out["config"] = formatExportWeaviateConfig(backend)
		}
	case vectorstore.RedisConfig:
		out["config"] = formatExportRedisConfig(&backend)
	case *vectorstore.RedisConfig:
		if backend != nil {
			out["config"] = formatExportRedisConfig(backend)
		}
	case vectorstore.QdrantConfig:
		out["config"] = formatExportQdrantConfig(&backend)
	case *vectorstore.QdrantConfig:
		if backend != nil {
			out["config"] = formatExportQdrantConfig(backend)
		}
	case vectorstore.PineconeConfig:
		out["config"] = formatExportPineconeConfig(&backend)
	case *vectorstore.PineconeConfig:
		if backend != nil {
			out["config"] = formatExportPineconeConfig(backend)
		}
	case vectorstore.ChromemConfig:
		if formatted := formatExportChromemConfig(&backend); len(formatted) > 0 {
			out["config"] = formatted
		}
	case *vectorstore.ChromemConfig:
		if backend != nil {
			if formatted := formatExportChromemConfig(backend); len(formatted) > 0 {
				out["config"] = formatted
			}
		}
	case map[string]any:
		if len(backend) > 0 {
			out["config"] = backend
		}
	default:
		if cfg != nil {
			if raw, err := json.Marshal(cfg); err == nil && len(raw) > 0 && string(raw) != "null" {
				var decoded any
				if err := json.Unmarshal(raw, &decoded); err == nil {
					if m, ok := decoded.(map[string]any); ok && len(m) > 0 {
						out["config"] = m
					}
				}
			}
		}
	}
	return out
}

func formatExportWeaviateConfig(c *vectorstore.WeaviateConfig) map[string]any {
	if c == nil {
		return nil
	}
	out := make(map[string]any)
	if c.Scheme != "" {
		out["scheme"] = c.Scheme
	}
	if v, ok := exportConfigSecretValue(c.Host); ok {
		out["host"] = v
	}
	if v, ok := exportConfigSecretValue(c.APIKey); ok {
		out["api_key"] = v
	}
	if c.GrpcConfig != nil {
		g := make(map[string]any)
		if v, ok := exportConfigSecretValue(c.GrpcConfig.Host); ok {
			g["host"] = v
		}
		if c.GrpcConfig.Secured {
			g["secured"] = true
		}
		if len(g) > 0 {
			out["grpc_config"] = g
		}
	}
	if len(c.Headers) > 0 {
		out["headers"] = c.Headers
	}
	if s := exportConfigDuration(c.Timeout); s != "" {
		out["timeout"] = s
	}
	return out
}

func formatExportRedisConfig(c *vectorstore.RedisConfig) map[string]any {
	if c == nil {
		return nil
	}
	out := make(map[string]any)
	// db is *SecretVar but schema wants an integer; coerce numeric literals.
	if c.Addr != nil {
		if v, ok := exportConfigSecretValue(c.Addr); ok {
			out["addr"] = v
		}
	}
	if v, ok := exportConfigSecretValue(c.Username); ok {
		out["username"] = v
	}
	if v, ok := exportConfigSecretValue(c.Password); ok {
		out["password"] = v
	}
	if c.DB != nil {
		if s := exportConfigSecretString(c.DB); s != "" {
			if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
				out["db"] = n
			} else {
				out["db"] = s
			}
		}
	}
	setSecretBool := func(sv *schemas.SecretVar, key string) {
		if sv == nil {
			return
		}
		if s := exportConfigSecretString(sv); s != "" {
			if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
				out[key] = b
			} else {
				out[key] = s
			}
		}
	}
	setSecretBool(c.UseTLS, "use_tls")
	setSecretBool(c.InsecureSkipVerify, "insecure_skip_verify")
	if v, ok := exportConfigSecretValue(c.CACertPEM); ok {
		out["ca_cert_pem"] = v
	}
	setSecretBool(c.ClusterMode, "cluster_mode")
	if c.PoolSize > 0 {
		out["pool_size"] = c.PoolSize
	}
	if c.MaxActiveConns > 0 {
		out["max_active_conns"] = c.MaxActiveConns
	}
	if c.MinIdleConns > 0 {
		out["min_idle_conns"] = c.MinIdleConns
	}
	if c.MaxIdleConns > 0 {
		out["max_idle_conns"] = c.MaxIdleConns
	}
	if s := exportConfigDuration(c.ConnMaxLifetime); s != "" {
		out["conn_max_lifetime"] = s
	}
	if s := exportConfigDuration(c.ConnMaxIdleTime); s != "" {
		out["conn_max_idle_time"] = s
	}
	if s := exportConfigDuration(c.DialTimeout); s != "" {
		out["dial_timeout"] = s
	}
	if s := exportConfigDuration(c.ReadTimeout); s != "" {
		out["read_timeout"] = s
	}
	if s := exportConfigDuration(c.WriteTimeout); s != "" {
		out["write_timeout"] = s
	}
	if s := exportConfigDuration(c.ContextTimeout); s != "" {
		out["context_timeout"] = s
	}
	return out
}

func formatExportQdrantConfig(c *vectorstore.QdrantConfig) map[string]any {
	if c == nil {
		return nil
	}
	out := make(map[string]any)
	if v, ok := exportConfigSecretStruct(c.Host); ok {
		out["host"] = v
	}
	// port is a SecretVar but schema wants an integer; coerce numeric literals.
	if s := exportConfigSecretString(&c.Port); s != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			out["port"] = n
		} else {
			out["port"] = s
		}
	}
	if v, ok := exportConfigSecretStruct(c.APIKey); ok {
		out["api_key"] = v
	}
	if s := exportConfigSecretString(&c.UseTLS); s != "" {
		if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
			out["use_tls"] = b
		} else {
			out["use_tls"] = s
		}
	}
	if s := exportConfigSecretString(&c.MaxRecvMsgSizeMB); s != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(s)); err == nil {
			out["max_recv_msg_size_mb"] = n
		} else {
			out["max_recv_msg_size_mb"] = s
		}
	}
	return out
}

func formatExportPineconeConfig(c *vectorstore.PineconeConfig) map[string]any {
	if c == nil {
		return nil
	}
	out := make(map[string]any)
	if v, ok := exportConfigSecretStruct(c.APIKey); ok {
		out["api_key"] = v
	}
	if v, ok := exportConfigSecretStruct(c.IndexHost); ok {
		out["index_host"] = v
	}
	return out
}

func formatExportChromemConfig(c *vectorstore.ChromemConfig) map[string]any {
	if c == nil {
		return nil
	}
	out := make(map[string]any)
	if strings.TrimSpace(c.Path) != "" {
		out["path"] = c.Path
	}
	if c.Compress {
		out["compress"] = true
	}
	return out
}

// formatExportLogsStoreConfig renders the effective logs-store config as
// {enabled, type, retention_days?, config, writer?, object_storage?} with
// SecretVars flattened to strings.
func formatExportLogsStoreConfig(c *logstore.Config) map[string]any {
	if c == nil {
		return nil
	}
	out := map[string]any{"enabled": c.Enabled, "type": string(c.Type)}
	if c.RetentionDays > 0 {
		out["retention_days"] = c.RetentionDays
	}
	switch cfg := c.Config.(type) {
	case *logstore.SQLiteConfig:
		if cfg != nil && cfg.Path != "" {
			out["config"] = map[string]any{"path": cfg.Path}
		}
	case logstore.SQLiteConfig:
		if cfg.Path != "" {
			out["config"] = map[string]any{"path": cfg.Path}
		}
	case *logstore.PostgresConfig:
		if cfg != nil {
			pg := formatExportPostgresConfig(&cfg.Config)
			if s := cfg.MatViewRefreshInterval; s != "" {
				pg["matview_refresh_interval"] = s
			}
			if s := cfg.MatViewRefreshTimeout; s != "" {
				pg["matview_refresh_timeout"] = s
			}
			if len(pg) > 0 {
				out["config"] = pg
			}
		}
	case logstore.PostgresConfig:
		pg := formatExportPostgresConfig(&cfg.Config)
		if s := cfg.MatViewRefreshInterval; s != "" {
			pg["matview_refresh_interval"] = s
		}
		if s := cfg.MatViewRefreshTimeout; s != "" {
			pg["matview_refresh_timeout"] = s
		}
		if len(pg) > 0 {
			out["config"] = pg
		}
	case *logstore.ClickHouseConfig:
		if cfg != nil {
			if formatted := formatExportClickHouseConfig(cfg); len(formatted) > 0 {
				out["config"] = formatted
			}
		}
	case logstore.ClickHouseConfig:
		if formatted := formatExportClickHouseConfig(&cfg); len(formatted) > 0 {
			out["config"] = formatted
		}
	default:
		if c.Config != nil {
			if raw, err := json.Marshal(c.Config); err == nil && len(raw) > 0 && string(raw) != "null" {
				var decoded any
				if err := json.Unmarshal(raw, &decoded); err == nil {
					if m, ok := decoded.(map[string]any); ok && len(m) > 0 {
						out["config"] = m
					}
				}
			}
		}
	}
	if c.Writer != nil {
		w := make(map[string]any)
		if c.Writer.MaxBatchSize > 0 {
			w["max_batch_size"] = c.Writer.MaxBatchSize
		}
		if c.Writer.BatchInterval != "" {
			w["batch_interval"] = c.Writer.BatchInterval
		}
		if c.Writer.MaxBatchBytes > 0 {
			w["max_batch_bytes"] = c.Writer.MaxBatchBytes
		}
		if c.Writer.WriteQueueCapacity > 0 {
			w["write_queue_capacity"] = c.Writer.WriteQueueCapacity
		}
		if c.Writer.DeferredUsageConcurrency > 0 {
			w["deferred_usage_concurrency"] = c.Writer.DeferredUsageConcurrency
		}
		if len(w) > 0 {
			out["writer"] = w
		}
	}
	if c.ObjectStorage != nil {
		if formatted := formatExportObjectStorageConfig(c.ObjectStorage); formatted != nil {
			out["object_storage"] = formatted
		}
	}
	if len(c.ObjectStorageExcludeFields) > 0 {
		out["object_storage_exclude_fields"] = c.ObjectStorageExcludeFields
	}
	return out
}

func formatExportClickHouseConfig(c *logstore.ClickHouseConfig) map[string]any {
	if c == nil {
		return nil
	}
	out := make(map[string]any)
	if v, ok := exportConfigSecretValue(c.Host); ok {
		out["host"] = v
	}
	if v, ok := exportConfigSecretValue(c.Port); ok {
		out["port"] = v
	}
	if v, ok := exportConfigSecretValue(c.Database); ok {
		out["database"] = v
	}
	if v, ok := exportConfigSecretValue(c.Username); ok {
		out["username"] = v
	}
	if v, ok := exportConfigSecretValue(c.Password); ok {
		out["password"] = v
	}
	if c.Protocol != "" {
		out["protocol"] = c.Protocol
	}
	if c.Secure {
		out["secure"] = true
	}
	if c.DialTimeout > 0 {
		out["dial_timeout"] = c.DialTimeout
	}
	if c.Cluster != "" {
		out["cluster"] = c.Cluster
	}
	return out
}

func formatExportObjectStorageConfig(c *objectstore.Config) map[string]any {
	if c == nil {
		return nil
	}
	out := map[string]any{"type": string(c.Type)}
	if v, ok := exportConfigSecretStruct(c.Bucket); ok {
		out["bucket"] = v
	}
	if strings.TrimSpace(c.Prefix) != "" {
		out["prefix"] = c.Prefix
	}
	if c.Compress {
		out["compress"] = true
	}
	if v, ok := exportConfigSecretValue(c.Region); ok {
		out["region"] = v
	}
	if v, ok := exportConfigSecretValue(c.Endpoint); ok {
		out["endpoint"] = v
	}
	if v, ok := exportConfigSecretValue(c.AccessKeyID); ok {
		out["access_key_id"] = v
	}
	if v, ok := exportConfigSecretValue(c.SecretAccessKey); ok {
		out["secret_access_key"] = v
	}
	if v, ok := exportConfigSecretValue(c.SessionToken); ok {
		out["session_token"] = v
	}
	if v, ok := exportConfigSecretValue(c.RoleARN); ok {
		out["role_arn"] = v
	}
	if c.ForcePathStyle {
		out["force_path_style"] = true
	}
	if v, ok := exportConfigSecretValue(c.Credentials); ok {
		out["credentials"] = v
	}
	if v, ok := exportConfigSecretValue(c.CredentialsJSON); ok {
		out["credentials_json"] = v
	}
	if v, ok := exportConfigSecretValue(c.ProjectID); ok {
		out["project_id"] = v
	}
	return out
}

// stripExportConfigHash removes every "config_hash" key from an exported
// config tree. Hashes are recomputed at load time and compared against the DB,
// so they are noise in a generated file — and stale ones mislead.
func stripExportConfigHash(v any) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	delete(m, "config_hash")
	for _, child := range m {
		switch c := child.(type) {
		case map[string]any:
			stripExportConfigHash(c)
		case []any:
			for _, item := range c {
				stripExportConfigHash(item)
			}
		}
	}
}

func formatExportClientConfig(c configstore.ClientConfig) map[string]any {
	out := make(map[string]any)

	// Fields with defaults (always include)
	out["drop_excess_requests"] = c.DropExcessRequests
	if c.InitialPoolSize > 0 {
		out["initial_pool_size"] = c.InitialPoolSize
	} else {
		out["initial_pool_size"] = 1000
	}

	if c.EnableLogging != nil {
		out["enable_logging"] = *c.EnableLogging
	} else {
		out["enable_logging"] = true
	}

	out["disable_content_logging"] = c.DisableContentLogging
	out["content_logging_on_error"] = c.ContentLoggingOnError
	out["retain_content_in_object_storage"] = c.RetainContentInObjectStorage
	out["allow_per_request_content_storage_override"] = c.AllowPerRequestContentStorageOverride
	out["allow_per_request_raw_override"] = c.AllowPerRequestRawOverride
	out["allow_direct_keys"] = c.AllowDirectKeys
	out["disable_db_pings_in_health"] = c.DisableDBPingsInHealth
	out["dump_errors_in_console_logs"] = c.DumpErrorsInConsoleLogs

	if c.LogRetentionDays > 0 {
		out["log_retention_days"] = c.LogRetentionDays
	} else {
		out["log_retention_days"] = 365
	}
	if c.ProxyLogRetentionDays > 0 {
		out["proxy_log_retention_days"] = c.ProxyLogRetentionDays
	} else {
		out["proxy_log_retention_days"] = 30
	}
	if c.ProxyStreamGenerateRetentionDays > 0 {
		out["proxy_stream_generate_retention_days"] = c.ProxyStreamGenerateRetentionDays
	} else {
		out["proxy_stream_generate_retention_days"] = 30
	}

	if c.AsyncJobResultTTL > 0 {
		out["async_job_result_ttl"] = c.AsyncJobResultTTL
	} else {
		out["async_job_result_ttl"] = 3600
	}

	if c.RoutingChainMaxDepth > 0 {
		out["routing_chain_max_depth"] = c.RoutingChainMaxDepth
	} else {
		out["routing_chain_max_depth"] = 10
	}

	out["hide_deleted_virtual_keys_in_filters"] = c.HideDeletedVirtualKeysInFilters
	out["enforce_auth_on_inference"] = c.EnforceAuthOnInference

	out["compat"] = map[string]any{
		"convert_text_to_chat":      c.Compat.ConvertTextToChat,
		"convert_chat_to_responses": c.Compat.ConvertChatToResponses,
		"should_drop_params":        c.Compat.ShouldDropParams,
		"should_convert_params":     c.Compat.ShouldConvertParams,
	}

	// Optional fields with no default: include ONLY if non-empty
	if len(c.PrometheusLabels) > 0 {
		out["prometheus_labels"] = c.PrometheusLabels
	}
	if len(c.AllowedOrigins) > 0 {
		out["allowed_origins"] = c.AllowedOrigins
	}
	if len(c.AllowedHeaders) > 0 {
		out["allowed_headers"] = c.AllowedHeaders
	}
	if len(c.RequiredHeaders) > 0 {
		out["required_headers"] = c.RequiredHeaders
	}
	if len(c.LoggingHeaders) > 0 {
		out["logging_headers"] = c.LoggingHeaders
	}
	if len(c.RedactSensitiveHeaders) > 0 {
		out["redact_sensitive_headers"] = c.RedactSensitiveHeaders
	}
	if len(c.WhitelistedRoutes) > 0 {
		out["whitelisted_routes"] = c.WhitelistedRoutes
	}
	if c.MaxRequestBodySizeMB > 0 {
		out["max_request_body_size_mb"] = c.MaxRequestBodySizeMB
	}
	if c.DualCredentialConflictBehavior != "" {
		out["dual_credential_conflict_behavior"] = c.DualCredentialConflictBehavior
	}
	if c.HeaderFilterConfig != nil && (len(c.HeaderFilterConfig.Allowlist) > 0 || len(c.HeaderFilterConfig.Denylist) > 0) {
		out["header_filter_config"] = c.HeaderFilterConfig
	}
	if c.MCPExternalClientURL != nil && (c.MCPExternalClientURL.Val != "" || c.MCPExternalClientURL.GetRawRef() != "") {
		out["mcp_external_client_url"] = c.MCPExternalClientURL
	}
	if c.MCPServerAuthMode != "" {
		out["mcp_server_auth_mode"] = c.MCPServerAuthMode
	}
	if c.OAuth2ServerConfig != nil {
		out["oauth2_server_config"] = c.OAuth2ServerConfig
	}

	return out
}

func formatExportProviderConfig(name schemas.ModelProvider, p *configstore.ProviderConfig) map[string]any {
	if p == nil {
		return nil
	}
	out := make(map[string]any)

	if len(p.Keys) > 0 {
		keysList := make([]map[string]any, len(p.Keys))
		for i, k := range p.Keys {
			km := map[string]any{
				"name": k.Name,
			}
			if k.Value.IsFromSecret() && k.Value.GetRawRef() != "" {
				km["value"] = k.Value.GetRawRef()
			} else if k.Value.Val != "" {
				km["value"] = k.Value.Val
			}
			if len(k.Models) > 0 {
				km["models"] = k.Models
			}
			if len(k.BlacklistedModels) > 0 {
				km["blacklisted_models"] = k.BlacklistedModels
			}
			if k.Weight > 0 {
				km["weight"] = k.Weight
			} else {
				km["weight"] = 1
			}
			if k.Enabled != nil {
				km["enabled"] = *k.Enabled
			}
			if len(k.Aliases) > 0 {
				km["aliases"] = k.Aliases
			}
			if k.AzureKeyConfig != nil {
				km["azure_key_config"] = k.AzureKeyConfig
			}
			if k.VertexKeyConfig != nil {
				km["vertex_key_config"] = k.VertexKeyConfig
			}
			if k.BedrockKeyConfig != nil {
				km["bedrock_key_config"] = k.BedrockKeyConfig
			}
			if k.BedrockMantleKeyConfig != nil {
				km["bedrock_mantle_key_config"] = k.BedrockMantleKeyConfig
			}
			if k.OllamaKeyConfig != nil {
				km["ollama_key_config"] = k.OllamaKeyConfig
			}
			if k.VLLMKeyConfig != nil {
				km["vllm_key_config"] = k.VLLMKeyConfig
			}
			if k.ReplicateKeyConfig != nil {
				km["replicate_key_config"] = k.ReplicateKeyConfig
			}
			if k.SGLKeyConfig != nil {
				km["sgl_key_config"] = k.SGLKeyConfig
			}
			if k.ModalKeyConfig != nil {
				km["modal_key_config"] = k.ModalKeyConfig
			}
			keysList[i] = km
		}
		out["keys"] = keysList
	} else {
		out["keys"] = []any{}
	}

	out["network_config"] = formatExportNetworkConfig(p.NetworkConfig)
	out["concurrency_and_buffer_size"] = formatExportConcurrencyAndBufferSize(p.ConcurrencyAndBufferSize)
	out["send_back_raw_request"] = p.SendBackRawRequest
	out["send_back_raw_response"] = p.SendBackRawResponse
	out["store_raw_request_response"] = p.StoreRawRequestResponse

	if p.ProxyConfig != nil {
		out["proxy_config"] = p.ProxyConfig
	}
	// custom_provider_config only exists for custom providers (names outside
	// schemas.StandardProviders). Standard providers never carry it, even when
	// a stale row has one attached.
	if !bifrost.IsStandardProvider(name) && p.CustomProviderConfig != nil {
		if formatted := formatExportCustomProviderConfig(p.CustomProviderConfig); len(formatted) > 0 {
			out["custom_provider_config"] = formatted
		}
	}
	if p.OpenAIConfig != nil {
		out["openai_config"] = p.OpenAIConfig
	}

	return out
}

func formatExportNetworkConfig(n *schemas.NetworkConfig) map[string]any {
	out := map[string]any{
		"default_request_timeout_in_seconds": schemas.DefaultRequestTimeoutInSeconds,
		"max_retries":                        0,
		"retry_backoff_initial":              500,
		"retry_backoff_max":                  5000,
		"allow_private_network":              false,
	}
	if n != nil {
		if n.BaseURL != "" {
			out["base_url"] = n.BaseURL
		}
		if len(n.ExtraHeaders) > 0 {
			out["extra_headers"] = n.ExtraHeaders
		}
		if n.DefaultRequestTimeoutInSeconds > 0 {
			out["default_request_timeout_in_seconds"] = n.DefaultRequestTimeoutInSeconds
		}
		if n.MaxRetries > 0 {
			out["max_retries"] = n.MaxRetries
		}
		if n.RetryBackoffInitial > 0 {
			out["retry_backoff_initial"] = int64(n.RetryBackoffInitial / time.Millisecond)
		}
		if n.RetryBackoffMax > 0 {
			out["retry_backoff_max"] = int64(n.RetryBackoffMax / time.Millisecond)
		}
		if n.EnforceHTTP2 {
			out["enforce_http2"] = n.EnforceHTTP2
		}
		if n.HTTP2PingIntervalInSeconds > 0 {
			out["http2_ping_interval_in_seconds"] = n.HTTP2PingIntervalInSeconds
		}
		if n.InsecureSkipVerify {
			out["insecure_skip_verify"] = n.InsecureSkipVerify
		}
		if n.CACertPEM != nil {
			if n.CACertPEM.IsFromSecret() && n.CACertPEM.GetRawRef() != "" {
				out["ca_cert_pem"] = n.CACertPEM.GetRawRef()
			} else if n.CACertPEM.Val != "" {
				out["ca_cert_pem"] = n.CACertPEM.Val
			}
		}
		if n.StreamIdleTimeoutInSeconds > 0 {
			out["stream_idle_timeout_in_seconds"] = n.StreamIdleTimeoutInSeconds
		}
		if n.KeepAliveTimeoutInSeconds > 0 {
			out["keep_alive_timeout_in_seconds"] = n.KeepAliveTimeoutInSeconds
		}
		if n.MaxConnsPerHost > 0 {
			out["max_conns_per_host"] = n.MaxConnsPerHost
		}
		if len(n.BetaHeaderOverrides) > 0 {
			out["beta_header_overrides"] = n.BetaHeaderOverrides
		}
		out["allow_private_network"] = n.AllowPrivateNetwork
	}
	return out
}

func formatExportConcurrencyAndBufferSize(c *schemas.ConcurrencyAndBufferSize) map[string]any {
	concurrency := schemas.DefaultConcurrency
	bufferSize := schemas.DefaultBufferSize
	if c != nil {
		if c.Concurrency > 0 {
			concurrency = c.Concurrency
		}
		if c.BufferSize > 0 {
			bufferSize = c.BufferSize
		}
	}
	return map[string]any{
		"concurrency": concurrency,
		"buffer_size": bufferSize,
	}
}

func formatExportFrameworkConfig(fc *configstoreTables.TableFrameworkConfig) map[string]any {
	if fc == nil {
		return nil
	}
	pricing := make(map[string]any)
	if fc.PricingURL != nil && *fc.PricingURL != "" {
		pricing["pricing_url"] = *fc.PricingURL
	}
	if fc.PricingSyncInterval != nil && *fc.PricingSyncInterval > 0 {
		pricing["pricing_sync_interval"] = *fc.PricingSyncInterval
	} else {
		pricing["pricing_sync_interval"] = 86400
	}
	if fc.ModelParametersURL != nil && *fc.ModelParametersURL != "" {
		pricing["model_parameters_url"] = *fc.ModelParametersURL
	}
	if fc.MCPLibraryURL != nil && *fc.MCPLibraryURL != "" {
		pricing["mcp_library_url"] = *fc.MCPLibraryURL
	}
	if fc.MCPLibrarySyncInterval != nil && *fc.MCPLibrarySyncInterval > 0 {
		pricing["mcp_library_sync_interval"] = *fc.MCPLibrarySyncInterval
	} else {
		pricing["mcp_library_sync_interval"] = 86400
	}
	if fc.LiveModelsSyncInterval != nil && *fc.LiveModelsSyncInterval > 0 {
		pricing["live_models_sync_interval"] = *fc.LiveModelsSyncInterval
	} else {
		pricing["live_models_sync_interval"] = 86400
	}
	return map[string]any{
		"pricing": pricing,
	}
}

func formatExportCustomProviderConfig(c *schemas.CustomProviderConfig) map[string]any {
	if c == nil {
		return nil
	}
	out := make(map[string]any)
	if c.BaseProviderType != "" {
		out["base_provider_type"] = c.BaseProviderType
	}
	if c.IsKeyLess {
		out["is_key_less"] = c.IsKeyLess
	}
	if c.DoesNotSendDoneMarker {
		out["does_not_send_done_marker"] = c.DoesNotSendDoneMarker
	}
	if c.WaitForUsage {
		out["wait_for_usage"] = c.WaitForUsage
	}
	// AllowedRequests nil means "all operations allowed" — omit the key rather
	// than materializing every default.
	if c.AllowedRequests != nil {
		out["allowed_requests"] = formatExportAllowedRequests(c.AllowedRequests)
	}
	if len(c.RequestPathOverrides) > 0 {
		out["request_path_overrides"] = c.RequestPathOverrides
	}
	return out
}

func formatExportAllowedRequests(ar *schemas.AllowedRequests) map[string]bool {
	if ar == nil {
		return map[string]bool{
			"list_models":             true,
			"text_completion":         true,
			"text_completion_stream":  true,
			"chat_completion":         true,
			"chat_completion_stream":  true,
			"responses":               true,
			"responses_stream":        true,
			"responses_retrieve":      true,
			"responses_delete":        true,
			"responses_cancel":        true,
			"responses_input_items":   true,
			"count_tokens":            true,
			"compaction":              true,
			"embedding":               true,
			"rerank":                  true,
			"ocr":                     true,
			"speech":                  true,
			"speech_stream":           true,
			"transcription":           true,
			"transcription_stream":    true,
			"image_generation":        true,
			"image_generation_stream": true,
			"image_edit":              true,
			"image_edit_stream":       true,
			"image_variation":         true,
			"video_generation":        true,
			"video_retrieve":          true,
			"video_download":          true,
			"video_delete":            true,
			"video_list":              true,
			"video_remix":             true,
			"batch_create":            true,
			"batch_list":              true,
			"batch_retrieve":          true,
			"batch_cancel":            true,
			"batch_delete":            true,
			"batch_results":           true,
			"file_upload":             true,
			"file_list":               true,
			"file_retrieve":           true,
			"file_delete":             true,
			"file_content":            true,
			"container_create":        true,
			"container_list":          true,
			"container_retrieve":      true,
			"container_delete":        true,
			"container_file_create":   true,
			"container_file_list":     true,
			"container_file_retrieve": true,
			"container_file_content":  true,
			"container_file_delete":   true,
			"passthrough":             true,
			"passthrough_stream":      true,
			"websocket_responses":     true,
			"realtime":                false,
			"cached_content_create":   true,
			"cached_content_list":     true,
			"cached_content_retrieve": true,
			"cached_content_update":   true,
			"cached_content_delete":   true,
		}
	}

	return map[string]bool{
		"list_models":             ar.ListModels,
		"text_completion":         ar.TextCompletion,
		"text_completion_stream":  ar.TextCompletionStream,
		"chat_completion":         ar.ChatCompletion,
		"chat_completion_stream":  ar.ChatCompletionStream,
		"responses":               ar.Responses,
		"responses_stream":        ar.ResponsesStream,
		"responses_retrieve":      ar.ResponsesRetrieve,
		"responses_delete":        ar.ResponsesDelete,
		"responses_cancel":        ar.ResponsesCancel,
		"responses_input_items":   ar.ResponsesInputItems,
		"count_tokens":            ar.CountTokens,
		"compaction":              ar.Compaction,
		"embedding":               ar.Embedding,
		"rerank":                  ar.Rerank,
		"decisions":               ar.Decision,
		"ocr":                     ar.OCR,
		"speech":                  ar.Speech,
		"speech_stream":           ar.SpeechStream,
		"transcription":           ar.Transcription,
		"transcription_stream":    ar.TranscriptionStream,
		"image_generation":        ar.ImageGeneration,
		"image_generation_stream": ar.ImageGenerationStream,
		"image_edit":              ar.ImageEdit,
		"image_edit_stream":       ar.ImageEditStream,
		"image_variation":         ar.ImageVariation,
		"video_generation":        ar.VideoGeneration,
		"video_edit":              ar.VideoEdit,
		"video_retrieve":          ar.VideoRetrieve,
		"video_download":          ar.VideoDownload,
		"video_delete":            ar.VideoDelete,
		"video_list":              ar.VideoList,
		"video_remix":             ar.VideoRemix,
		"batch_create":            ar.BatchCreate,
		"batch_list":              ar.BatchList,
		"batch_retrieve":          ar.BatchRetrieve,
		"batch_cancel":            ar.BatchCancel,
		"batch_delete":            ar.BatchDelete,
		"batch_results":           ar.BatchResults,
		"file_upload":             ar.FileUpload,
		"file_list":               ar.FileList,
		"file_retrieve":           ar.FileRetrieve,
		"file_delete":             ar.FileDelete,
		"file_content":            ar.FileContent,
		"container_create":        ar.ContainerCreate,
		"container_list":          ar.ContainerList,
		"container_retrieve":      ar.ContainerRetrieve,
		"container_delete":        ar.ContainerDelete,
		"container_file_create":   ar.ContainerFileCreate,
		"container_file_list":     ar.ContainerFileList,
		"container_file_retrieve": ar.ContainerFileRetrieve,
		"container_file_content":  ar.ContainerFileContent,
		"container_file_delete":   ar.ContainerFileDelete,
		"passthrough":             ar.Passthrough,
		"passthrough_stream":      ar.PassthroughStream,
		"websocket_responses":     ar.WebSocketResponses,
		"realtime":                ar.Realtime,
		"cached_content_create":   ar.CachedContentCreate,
		"cached_content_list":     ar.CachedContentList,
		"cached_content_retrieve": ar.CachedContentRetrieve,
		"cached_content_update":   ar.CachedContentUpdate,
		"cached_content_delete":   ar.CachedContentDelete,
	}
}

func formatExportMCPConfig(m *schemas.MCPConfig) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any)
	if len(m.ClientConfigs) > 0 {
		out["client_configs"] = m.ClientConfigs
	}
	if m.ToolManagerConfig != nil {
		out["tool_manager_config"] = m.ToolManagerConfig
	}
	if m.ToolSyncInterval > 0 {
		out["tool_sync_interval"] = m.ToolSyncInterval
	}
	return out
}

func formatExportGovernanceConfig(g *configstore.GovernanceConfig) map[string]any {
	if g == nil {
		return nil
	}
	out := make(map[string]any)
	if g.AuthConfig != nil {
		out["auth_config"] = g.AuthConfig
	}
	if len(g.VirtualKeys) > 0 {
		vks := make([]any, 0, len(g.VirtualKeys))
		for i := range g.VirtualKeys {
			vks = append(vks, formatExportVirtualKey(&g.VirtualKeys[i]))
		}
		out["virtual_keys"] = vks
	}
	if len(g.Teams) > 0 {
		teams := make([]any, 0, len(g.Teams))
		for i := range g.Teams {
			teams = append(teams, formatExportTeam(&g.Teams[i]))
		}
		out["teams"] = teams
	}
	if len(g.Customers) > 0 {
		customers := make([]any, 0, len(g.Customers))
		for i := range g.Customers {
			customers = append(customers, formatExportCustomer(&g.Customers[i]))
		}
		out["customers"] = customers
	}
	if len(g.Budgets) > 0 {
		budgets := make([]any, 0, len(g.Budgets))
		for i := range g.Budgets {
			budgets = append(budgets, formatExportBudget(&g.Budgets[i]))
		}
		out["budgets"] = budgets
	}
	if len(g.RateLimits) > 0 {
		limits := make([]any, 0, len(g.RateLimits))
		for i := range g.RateLimits {
			limits = append(limits, formatExportRateLimit(&g.RateLimits[i]))
		}
		out["rate_limits"] = limits
	}
	if len(g.ModelConfigs) > 0 {
		mcs := make([]any, 0, len(g.ModelConfigs))
		for i := range g.ModelConfigs {
			mcs = append(mcs, formatExportModelConfig(&g.ModelConfigs[i]))
		}
		out["model_configs"] = mcs
	}
	if len(g.Providers) > 0 {
		provs := make([]any, 0, len(g.Providers))
		for i := range g.Providers {
			provs = append(provs, formatExportGovernanceProvider(&g.Providers[i]))
		}
		out["providers"] = provs
	}
	if len(g.RoutingRules) > 0 {
		rules := make([]any, 0, len(g.RoutingRules))
		for i := range g.RoutingRules {
			rules = append(rules, formatExportRoutingRule(&g.RoutingRules[i]))
		}
		out["routing_rules"] = rules
	}
	if len(g.PricingOverrides) > 0 {
		overrides := make([]any, 0, len(g.PricingOverrides))
		for i := range g.PricingOverrides {
			overrides = append(overrides, formatExportPricingOverride(&g.PricingOverrides[i]))
		}
		out["pricing_overrides"] = overrides
	}
	if g.ComplexityAnalyzerConfig != nil {
		out["complexity_analyzer_config"] = g.ComplexityAnalyzerConfig
	}
	return out
}

// The formatExport* family below re-emits governance rows using only fields
// transports/config.schema.json accepts. In particular they drop every
// config_hash (recomputed at load), DB timestamps, usage counters, and
// relation expansions — none of which belong in a generated file.

func formatExportVirtualKey(vk *configstoreTables.TableVirtualKey) map[string]any {
	if vk == nil {
		return nil
	}
	out := map[string]any{"id": vk.ID, "name": vk.Name}
	if vk.Description != "" {
		out["description"] = vk.Description
	}
	if s := exportConfigSecretString(&vk.Value); s != "" {
		out["value"] = s
	}
	if vk.IsActive != nil {
		out["is_active"] = *vk.IsActive
	}
	if vk.ExpiresAt != nil && !vk.ExpiresAt.IsZero() {
		out["expires_at"] = vk.ExpiresAt.UTC().Format(time.RFC3339)
	}
	if vk.CalendarAligned {
		out["calendar_aligned"] = true
	}
	if vk.AllowAllProviders {
		out["allow_all_providers"] = true
	}
	if vk.TeamID != nil && *vk.TeamID != "" {
		out["team_id"] = *vk.TeamID
	}
	if vk.CustomerID != nil && *vk.CustomerID != "" {
		out["customer_id"] = *vk.CustomerID
	}
	if vk.RateLimitID != nil && *vk.RateLimitID != "" {
		out["rate_limit_id"] = *vk.RateLimitID
	}
	if len(vk.ProviderConfigs) > 0 {
		pcs := make([]any, 0, len(vk.ProviderConfigs))
		for i := range vk.ProviderConfigs {
			pcs = append(pcs, formatExportVKProviderConfig(&vk.ProviderConfigs[i]))
		}
		out["provider_configs"] = pcs
	}
	if len(vk.MCPConfigs) > 0 {
		mcs := make([]any, 0, len(vk.MCPConfigs))
		for i := range vk.MCPConfigs {
			mcs = append(mcs, formatExportVKMCPConfig(&vk.MCPConfigs[i]))
		}
		out["mcp_configs"] = mcs
	}
	return out
}

func formatExportVKProviderConfig(pc *configstoreTables.TableVirtualKeyProviderConfig) map[string]any {
	if pc == nil {
		return nil
	}
	out := map[string]any{"provider": pc.Provider}
	if pc.Weight != nil {
		out["weight"] = *pc.Weight
	}
	if len(pc.AllowedModels) > 0 {
		out["allowed_models"] = []string(pc.AllowedModels)
	}
	if len(pc.BlacklistedModels) > 0 {
		out["blacklisted_models"] = []string(pc.BlacklistedModels)
	}
	if pc.AllowAllKeys {
		out["allow_all_keys"] = true
	}
	if pc.RateLimitID != nil && *pc.RateLimitID != "" {
		out["rate_limit_id"] = *pc.RateLimitID
	}
	if keyIDs := pc.KeyIDs(); len(keyIDs) > 0 {
		out["key_ids"] = append([]string(nil), keyIDs...)
	}
	return out
}

func formatExportVKMCPConfig(mc *configstoreTables.TableVirtualKeyMCPConfig) map[string]any {
	if mc == nil {
		return nil
	}
	out := make(map[string]any)
	if mc.MCPClientName != "" {
		out["mcp_client_name"] = mc.MCPClientName
	} else if mc.MCPClientID != 0 {
		out["mcp_client_id"] = mc.MCPClientID
	}
	if len(mc.ToolsToExecute) > 0 {
		out["tools_to_execute"] = []string(mc.ToolsToExecute)
	}
	return out
}

func formatExportTeam(t *configstoreTables.TableTeam) map[string]any {
	if t == nil {
		return nil
	}
	out := map[string]any{"id": t.ID, "name": t.Name}
	if t.SourceID != nil && *t.SourceID != "" {
		out["source_id"] = *t.SourceID
	}
	if t.CustomerID != nil && *t.CustomerID != "" {
		out["customer_id"] = *t.CustomerID
	}
	if t.RateLimitID != nil && *t.RateLimitID != "" {
		out["rate_limit_id"] = *t.RateLimitID
	}
	if len(t.ParsedProfile) > 0 {
		out["profile"] = t.ParsedProfile
	}
	if len(t.ParsedConfig) > 0 {
		out["config"] = t.ParsedConfig
	}
	if len(t.ParsedClaims) > 0 {
		out["claims"] = t.ParsedClaims
	}
	if t.CalendarAligned {
		out["calendar_aligned"] = true
	}
	return out
}

func formatExportCustomer(c *configstoreTables.TableCustomer) map[string]any {
	if c == nil {
		return nil
	}
	out := map[string]any{"id": c.ID, "name": c.Name}
	if len(c.Budgets) > 0 {
		bs := make([]any, 0, len(c.Budgets))
		for i := range c.Budgets {
			bs = append(bs, formatExportBudget(&c.Budgets[i]))
		}
		out["budgets"] = bs
	}
	if c.BudgetID != nil && *c.BudgetID != "" {
		out["budget_id"] = *c.BudgetID
	}
	if c.RateLimitID != nil && *c.RateLimitID != "" {
		out["rate_limit_id"] = *c.RateLimitID
	}
	if c.CalendarAligned {
		out["calendar_aligned"] = true
	}
	return out
}

func formatExportBudget(b *configstoreTables.TableBudget) map[string]any {
	if b == nil {
		return nil
	}
	out := map[string]any{"id": b.ID, "max_limit": b.MaxLimit, "reset_duration": b.ResetDuration}
	if b.ResetConfig != nil {
		if raw, err := json.Marshal(b.ResetConfig); err == nil {
			var decoded any
			if err := json.Unmarshal(raw, &decoded); err == nil {
				if m, ok := decoded.(map[string]any); ok && len(m) > 0 {
					out["reset_config"] = m
				}
			}
		}
	}
	if b.CurrentUsage != 0 {
		out["current_usage"] = b.CurrentUsage
	}
	if !b.LastReset.IsZero() {
		out["last_reset"] = b.LastReset.UTC().Format(time.RFC3339)
	}
	if b.VirtualKeyID != nil && *b.VirtualKeyID != "" {
		out["virtual_key_id"] = *b.VirtualKeyID
	}
	if b.ProviderConfigID != nil {
		out["provider_config_id"] = *b.ProviderConfigID
	}
	if b.ModelConfigID != nil && *b.ModelConfigID != "" {
		out["model_config_id"] = *b.ModelConfigID
	}
	if b.CustomerID != nil && *b.CustomerID != "" {
		out["customer_id"] = *b.CustomerID
	}
	if b.TeamID != nil && *b.TeamID != "" {
		out["team_id"] = *b.TeamID
	}
	if b.OverrideAmount != 0 {
		out["override_amount"] = b.OverrideAmount
	}
	if b.OverrideMode != "" {
		out["override_mode"] = string(b.OverrideMode)
	}
	if b.OverrideCyclesRemaining != 0 {
		out["override_cycles_remaining"] = b.OverrideCyclesRemaining
	}
	if b.OverrideCyclesTotal != 0 {
		out["override_cycles_total"] = b.OverrideCyclesTotal
	}
	if b.OverrideAnchorReset != nil && !b.OverrideAnchorReset.IsZero() {
		out["override_anchor_reset"] = b.OverrideAnchorReset.UTC().Format(time.RFC3339)
	}
	return out
}

func formatExportRateLimit(rl *configstoreTables.TableRateLimit) map[string]any {
	if rl == nil {
		return nil
	}
	out := map[string]any{"id": rl.ID}
	if rl.TokenMaxLimit != nil {
		out["token_max_limit"] = *rl.TokenMaxLimit
	}
	if rl.TokenResetDuration != nil && *rl.TokenResetDuration != "" {
		out["token_reset_duration"] = *rl.TokenResetDuration
	}
	if rl.TokenCurrentUsage != 0 {
		out["token_current_usage"] = rl.TokenCurrentUsage
	}
	if !rl.TokenLastReset.IsZero() {
		out["token_last_reset"] = rl.TokenLastReset.UTC().Format(time.RFC3339)
	}
	if rl.RequestMaxLimit != nil {
		out["request_max_limit"] = *rl.RequestMaxLimit
	}
	if rl.RequestResetDuration != nil && *rl.RequestResetDuration != "" {
		out["request_reset_duration"] = *rl.RequestResetDuration
	}
	if rl.RequestCurrentUsage != 0 {
		out["request_current_usage"] = rl.RequestCurrentUsage
	}
	if !rl.RequestLastReset.IsZero() {
		out["request_last_reset"] = rl.RequestLastReset.UTC().Format(time.RFC3339)
	}
	return out
}

func formatExportModelConfig(mc *configstoreTables.TableModelConfig) map[string]any {
	if mc == nil {
		return nil
	}
	out := map[string]any{"id": mc.ID, "model_name": mc.ModelName}
	if mc.Provider != nil && *mc.Provider != "" {
		out["provider"] = *mc.Provider
	}
	if mc.Scope != "" {
		out["scope"] = mc.Scope
	}
	if mc.ScopeID != nil && *mc.ScopeID != "" {
		out["scope_id"] = *mc.ScopeID
	}
	if mc.BudgetID != nil && *mc.BudgetID != "" {
		out["budget_id"] = *mc.BudgetID
	}
	if len(mc.BudgetIDs) > 0 {
		out["budget_ids"] = append([]string(nil), mc.BudgetIDs...)
	}
	if mc.RateLimitID != nil && *mc.RateLimitID != "" {
		out["rate_limit_id"] = *mc.RateLimitID
	}
	return out
}

func formatExportGovernanceProvider(p *configstoreTables.TableProvider) map[string]any {
	if p == nil {
		return nil
	}
	out := map[string]any{"name": p.Name}
	if p.ID != 0 {
		out["id"] = p.ID
	}
	if p.Description != "" {
		out["description"] = p.Description
	}
	if p.BudgetID != nil && *p.BudgetID != "" {
		out["budget_id"] = *p.BudgetID
	}
	if p.RateLimitID != nil && *p.RateLimitID != "" {
		out["rate_limit_id"] = *p.RateLimitID
	}
	if p.SendBackRawRequest {
		out["send_back_raw_request"] = true
	}
	if p.SendBackRawResponse {
		out["send_back_raw_response"] = true
	}
	if p.StoreRawRequestResponse {
		out["store_raw_request_response"] = true
	}
	return out
}

func formatExportRoutingRule(r *configstoreTables.TableRoutingRule) map[string]any {
	if r == nil {
		return nil
	}
	out := map[string]any{"id": r.ID, "name": r.Name}
	if r.Description != "" {
		out["description"] = r.Description
	}
	if r.Enabled != nil {
		out["enabled"] = *r.Enabled
	} else {
		out["enabled"] = true
	}
	if r.CelExpression != "" {
		out["cel_expression"] = r.CelExpression
	}
	if r.Strategy != "" {
		out["strategy"] = r.Strategy
	}
	if len(r.Targets) > 0 {
		targets := make([]any, 0, len(r.Targets))
		for i := range r.Targets {
			t := map[string]any{"weight": r.Targets[i].Weight}
			if r.Targets[i].Provider != nil && *r.Targets[i].Provider != "" {
				t["provider"] = *r.Targets[i].Provider
			}
			if r.Targets[i].Model != nil && *r.Targets[i].Model != "" {
				t["model"] = *r.Targets[i].Model
			}
			if r.Targets[i].Priority != nil {
				t["priority"] = *r.Targets[i].Priority
			}
			targets = append(targets, t)
		}
		out["targets"] = targets
	}
	if len(r.ParsedFallbacks) > 0 {
		out["fallbacks"] = r.ParsedFallbacks
	}
	if len(r.ParsedQuery) > 0 {
		out["query"] = r.ParsedQuery
	}
	if r.Scope != "" {
		out["scope"] = r.Scope
	}
	if r.ScopeID != nil && *r.ScopeID != "" {
		out["scope_id"] = *r.ScopeID
	}
	if r.ChainRule {
		out["chain_rule"] = true
	}
	if r.Priority != 0 {
		out["priority"] = r.Priority
	}
	return out
}

func formatExportPricingOverride(po *configstoreTables.TablePricingOverride) map[string]any {
	if po == nil {
		return nil
	}
	out := map[string]any{"id": po.ID}
	if po.Name != "" {
		out["name"] = po.Name
	}
	if po.ScopeKind != "" {
		out["scope_kind"] = po.ScopeKind
	}
	if po.VirtualKeyID != nil && *po.VirtualKeyID != "" {
		out["virtual_key_id"] = *po.VirtualKeyID
	}
	if po.UserID != nil && *po.UserID != "" {
		out["user_id"] = *po.UserID
	}
	if po.ProviderID != nil && *po.ProviderID != "" {
		out["provider_id"] = *po.ProviderID
	}
	if po.ProviderKeyID != nil && *po.ProviderKeyID != "" {
		out["provider_key_id"] = *po.ProviderKeyID
	}
	if po.MatchType != "" {
		out["match_type"] = po.MatchType
	}
	if po.Pattern != "" {
		out["pattern"] = po.Pattern
	}
	if len(po.RequestTypes) > 0 {
		rt := make([]string, 0, len(po.RequestTypes))
		for _, r := range po.RequestTypes {
			rt = append(rt, string(r))
		}
		out["request_types"] = rt
	}
	if po.PricingPatchJSON != "" {
		out["pricing_patch"] = po.PricingPatchJSON
	}
	// config_hash intentionally omitted: recomputed at load.
	return out
}

// updateMetadata handles POST /api/config/metadata - merges a JSON object of
// key/value pairs into the ClientConfig metadata blob. Keys with a nil value
// are removed. Intended for UI/admin preferences (onboarding state, dismissed
// tooltips, etc.) and is auth-gated by the same middleware as the rest of /api/config.
func (h *ConfigHandler) updateMetadata(ctx *fasthttp.RequestCtx) {
	if h.store.ConfigStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "config store not available")
		return
	}
	var patch map[string]any
	if err := json.Unmarshal(ctx.PostBody(), &patch); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "Invalid request payload")
		return
	}
	if len(patch) == 0 {
		SendError(ctx, fasthttp.StatusBadRequest, "patch body must contain at least one key")
		return
	}
	// A missing row reads as an empty map, so any error here is a real read failure.
	current, err := h.store.ConfigStore.GetClientMetadata(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to read metadata: %v", err))
		return
	}
	before := map[string]any{}
	for k := range patch {
		if v, ok := current[k]; ok {
			before[k] = v
		}
	}
	if err := h.store.ConfigStore.UpdateClientMetadata(ctx, patch); err != nil {
		if errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusConflict, fmt.Sprintf("failed to update metadata: %v", err))
			return
		}
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to update metadata: %v", err))
		return
	}
	after := map[string]any{}
	for k, v := range patch {
		if v != nil {
			after[k] = v
		}
	}
	lib.RecordAuditChange(ctx, "config_metadata.updated", "config_metadata", "client_metadata", "Client metadata", before, after)
	SendJSON(ctx, map[string]any{"success": true})
}

// authConfigWithSetupToken extends the persisted AuthConfig shape with the
// one-time bootstrap setup_token field, for the auth_config object in PUT
// /api/config requests only. setup_token lives here (nested under auth_config
// on the wire) rather than directly on configstore.AuthConfig because that
// type is also what gets persisted to and read back from the DB via
// UpdateAuthConfig/GetAuthConfig; keeping SetupToken off it means there's no
// risk of it ever being written to storage or echoed back by GET /api/config.
type authConfigWithSetupToken struct {
	configstore.AuthConfig
	// SetupToken is the operator-configured bootstrap token (see AuthMiddleware.bootstrapToken):
	// required to create the very first admin account, and accepted as proof of control for
	// changes made while dashboard auth is disabled. It is never persisted.
	SetupToken      string `json:"setup_token,omitempty"`
	CurrentPassword string `json:"current_password,omitempty"` // stored admin password, proves control while auth is disabled; never persisted
}

// updateConfig updates the core configuration settings.
// Currently, it supports hot-reloading of the `drop_excess_requests` setting.
// Note that settings like `prometheus_labels` cannot be changed at runtime.
func (h *ConfigHandler) updateConfig(ctx *fasthttp.RequestCtx) {
	if h.store.ConfigStore == nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "Config store not initialized")
		return
	}
	// Overlapping saves would each snapshot the same live config and race its
	// publication, so a later save could undo an earlier one.
	h.saveMu.Lock()
	defer h.saveMu.Unlock()

	payload := struct {
		ClientConfig    configstore.ClientConfig               `json:"client_config"`
		FrameworkConfig configstoreTables.TableFrameworkConfig `json:"framework_config"`
		AuthConfig      *authConfigWithSetupToken              `json:"auth_config"`
	}{}

	if err := json.Unmarshal(ctx.PostBody(), &payload); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "Invalid request payload")
		return
	}
	var requestFields struct {
		ClientConfig map[string]json.RawMessage `json:"client_config"`
	}
	if err := json.Unmarshal(ctx.PostBody(), &requestFields); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "Invalid request payload")
		return
	}
	clientConfigFields := requestFields.ClientConfig

	// Validate MCP external URL overrides up front — the rest of this handler
	// applies live mutations (drop-excess flag, MCP tool-manager reload, compat
	// plugin reload, in-memory MCP config) before persisting, so a late
	// rejection would leave the process in a partially-updated state.
	if err := configstore.ValidatePublicBaseURL(payload.ClientConfig.MCPExternalClientURL.GetValue()); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("mcp_external_client_url %v", err))
		return
	}
	if err := lib.ValidateClientMetadataURL(payload.ClientConfig.MCPClientMetadataURL.GetValue()); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("mcp_client_metadata_url %v", err))
		return
	}
	payload.ClientConfig.MCPOAuthClientName = strings.TrimSpace(payload.ClientConfig.MCPOAuthClientName)
	payload.ClientConfig.MCPOAuthClientURI = strings.TrimSpace(payload.ClientConfig.MCPOAuthClientURI)
	payload.ClientConfig.MCPOAuthLogoURI = strings.TrimSpace(payload.ClientConfig.MCPOAuthLogoURI)
	if err := lib.ValidateMCPOAuthClientName(payload.ClientConfig.MCPOAuthClientName); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("mcp_oauth_client_name %v", err))
		return
	}
	if err := lib.ValidateMCPOAuthClientLink(payload.ClientConfig.MCPOAuthClientURI); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("mcp_oauth_client_uri %v", err))
		return
	}
	if err := lib.ValidateMCPOAuthClientLink(payload.ClientConfig.MCPOAuthLogoURI); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("mcp_oauth_logo_uri %v", err))
		return
	}
	if err := configstore.ValidatePublicBaseURL(payload.ClientConfig.SkillsExternalClientURL.GetValue()); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("skills_external_client_url %v", err))
		return
	}
	_, objectStorageTagsSent := clientConfigFields["object_storage_tags"]
	h.store.Mu.RLock()
	storedObjectStorageTags := h.store.ClientConfig.ObjectStorageTags
	h.store.Mu.RUnlock()
	// Only a changed tag config is checked, so a save from another settings page is not blocked by an env var unset on this node.
	if objectStorageTagsSent && !configstore.ObjectStorageTagsEqual(payload.ClientConfig.ObjectStorageTags, storedObjectStorageTags) {
		if err := logstore.ValidateObjectStorageTags(payload.ClientConfig.ObjectStorageTags); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("object_storage_tags: %v", err))
			return
		}
	}
	if err := configstore.ValidatePublicBaseURL(payload.ClientConfig.A2AExternalClientURL.GetValue()); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("a2a_external_client_url %v", err))
		return
	}
	if err := configstore.ValidatePublicBaseURL(payload.ClientConfig.BifrostURL.GetValue()); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("bifrost_url %v", err))
		return
	}
	if payload.FrameworkConfig.OpenAPIURL != nil {
		if err := configstore.ValidateOpenAPIURL(*payload.FrameworkConfig.OpenAPIURL); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("openapi_url %v", err))
			return
		}
	}

	// enforce_vk_object_ownership is a plain bool that defaults to true, so a JSON null would
	// decode as true and silently re-enable ownership. Refuse it; omit the field to keep the stored value.
	if raw, present := clientConfigFields["enforce_vk_object_ownership"]; present && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		SendError(ctx, fasthttp.StatusBadRequest, "enforce_vk_object_ownership must be true or false")
		return
	}
	// The access-profile user key settings are plain bools that default to false, so a JSON null would
	// decode as false and silently hand user key creation or deletion back to access profiles. Refuse
	// it; omit the field to keep the stored value.
	for _, field := range []string{"skip_access_profile_user_virtual_key_creation", "skip_access_profile_user_virtual_key_deletion"} {
		if raw, present := clientConfigFields[field]; present && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			SendError(ctx, fasthttp.StatusBadRequest, field+" must be true or false")
			return
		}
	}
	// A JSON null would decode as 0 and silently reset the limit; an explicit 0 is the reset.
	if raw, present := clientConfigFields["mcp_openapi_max_spec_mb"]; present && bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("mcp_openapi_max_spec_mb must be an integer between 0 (the default, 32) and %d", maxMCPOpenAPISpecMB))
		return
	}

	// vk_rotation_cooldown bounds: negative is meaningless, and anything past 30
	// days keeps a retired credential alive long enough to defeat the rotation.
	if payload.ClientConfig.VKRotationCooldown < 0 {
		SendError(ctx, fasthttp.StatusBadRequest, "vk_rotation_cooldown must not be negative")
		return
	}
	if payload.ClientConfig.VKRotationCooldown.D() > configstore.MaxVKRotationCooldown {
		SendError(ctx, fasthttp.StatusBadRequest, "vk_rotation_cooldown must not exceed 30 days")
		return
	}

	// Fetching existing framework config. The URL checks below skip a URL equal
	// to the stored one, so a save that sends the stored config back is not
	// refused for a URL only config.json may set, such as a file:// catalog.
	frameworkConfig, err := h.store.ConfigStore.GetFrameworkConfig(ctx)
	if err != nil {
		logger.Warn("failed to get framework config from store: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get framework config from store: %v", err))
		return
	}
	var storedPricingURL, storedModelParametersURL, storedMCPLibraryURL *string
	if frameworkConfig != nil {
		storedPricingURL, storedModelParametersURL, storedMCPLibraryURL = frameworkConfig.PricingURL, frameworkConfig.ModelParametersURL, frameworkConfig.MCPLibraryURL
	}

	// Validating framework config. An empty pricing_url or model_parameters_url
	// (what the UI sends when the field is cleared) resets it to the default.
	if payload.FrameworkConfig.PricingURL != nil && strings.TrimSpace(*payload.FrameworkConfig.PricingURL) == "" {
		payload.FrameworkConfig.PricingURL = bifrost.Ptr(modelcatalog.DefaultPricingURL)
	}
	if payload.FrameworkConfig.ModelParametersURL != nil && strings.TrimSpace(*payload.FrameworkConfig.ModelParametersURL) == "" {
		payload.FrameworkConfig.ModelParametersURL = bifrost.Ptr(modelcatalog.DefaultModelParametersURL)
	}
	if payload.FrameworkConfig.PricingURL != nil && *payload.FrameworkConfig.PricingURL != modelcatalog.DefaultPricingURL &&
		!sameAsStoredURL(*payload.FrameworkConfig.PricingURL, storedPricingURL) {
		if err := checkURLAccessibility(*payload.FrameworkConfig.PricingURL); err != nil {
			logger.Warn("failed to check the accessibility of the pricing URL: %v", err)
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("failed to check the accessibility of the pricing URL: %v", err))
			return
		}
	}
	if payload.FrameworkConfig.ModelParametersURL != nil && *payload.FrameworkConfig.ModelParametersURL != modelcatalog.DefaultModelParametersURL &&
		!sameAsStoredURL(*payload.FrameworkConfig.ModelParametersURL, storedModelParametersURL) {
		if err := checkURLAccessibility(*payload.FrameworkConfig.ModelParametersURL); err != nil {
			logger.Warn("failed to check the accessibility of the model parameters URL: %v", err)
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("failed to check the accessibility of the model parameters URL: %v", err))
			return
		}
	}

	// Checking the pricing sync interval
	if payload.FrameworkConfig.PricingSyncInterval != nil && *payload.FrameworkConfig.PricingSyncInterval <= 0 {
		logger.Warn("pricing sync interval must be greater than 0")
		SendError(ctx, fasthttp.StatusBadRequest, "pricing sync interval must be greater than 0")
		return
	}

	// Validate MCP library catalog URL override (only when set, non-default and changed)
	if payload.FrameworkConfig.MCPLibraryURL != nil && *payload.FrameworkConfig.MCPLibraryURL != "" && *payload.FrameworkConfig.MCPLibraryURL != modelcatalog.DefaultMCPLibraryURL &&
		!sameAsStoredURL(*payload.FrameworkConfig.MCPLibraryURL, storedMCPLibraryURL) {
		if err := checkURLAccessibility(*payload.FrameworkConfig.MCPLibraryURL); err != nil {
			logger.Warn("failed to check the accessibility of the MCP library URL: %v", err)
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("failed to check the accessibility of the MCP library URL: %v", err))
			return
		}
	}
	// Checking the MCP library sync interval: 0 disables background sync, as in
	// config.json; otherwise the same minimum the config schema enforces.
	if v := payload.FrameworkConfig.MCPLibrarySyncInterval; v != nil && *v != modelcatalog.MCPLibrarySyncDisabled && *v < modelcatalog.MinimumPricingSyncIntervalSec {
		msg := fmt.Sprintf("MCP library sync interval must be 0 (disabled) or at least %d seconds", modelcatalog.MinimumPricingSyncIntervalSec)
		logger.Warn(msg)
		SendError(ctx, fasthttp.StatusBadRequest, msg)
		return
	}
	// Checking the live models sync interval. Unlike the intervals above, 0 is
	// accepted: it is the documented way to turn the background refresher off.
	if payload.FrameworkConfig.LiveModelsSyncInterval != nil {
		interval := *payload.FrameworkConfig.LiveModelsSyncInterval
		if interval < 0 {
			logger.Warn("live models sync interval cannot be negative")
			SendError(ctx, fasthttp.StatusBadRequest, "live models sync interval cannot be negative (use 0 to disable background refresh)")
			return
		}
		if interval > 0 && interval < modelcatalog.MinimumLiveModelsSyncIntervalSec {
			logger.Warn("live models sync interval is below the minimum of %d seconds", modelcatalog.MinimumLiveModelsSyncIntervalSec)
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("live models sync interval must be 0 (disabled) or at least %d seconds", modelcatalog.MinimumLiveModelsSyncIntervalSec))
			return
		}
	}

	// Snapshot the live config under the same lock used by reloads and runtime readers.
	h.store.Mu.RLock()
	currentSnapshot := *h.store.ClientConfig
	currentSnapshot.A2APrivateAllowlist = slices.Clone(currentSnapshot.A2APrivateAllowlist)
	h.store.Mu.RUnlock()
	currentConfig := &currentSnapshot
	// Build the update on an independent copy: the live config must not
	// change until persistence succeeds, or a failed store write would leave
	// memory ahead of the database. A shallow copy is enough because every
	// edit below replaces a whole field; nothing mutates through the shared
	// pointer or slice fields.
	copied := *currentConfig
	updatedConfig := &copied
	before := lib.AuditSnapshot(currentConfig.Redacted())

	// Validate first-admin setup before any live mutation or persistence below.
	var existingAuthConfig *configstore.AuthConfig
	var initialPasswordHash string
	if payload.AuthConfig != nil {
		var err error
		existingAuthConfig, err = h.store.ConfigStore.GetAuthConfig(ctx)
		if err != nil && !errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get auth config from store: %v", err))
			return
		}
		if existingAuthConfig == nil && payload.AuthConfig.IsEnabled {
			if !isSetupTokenAuthenticated(ctx) && !h.configManager.ValidateSetupToken(payload.AuthConfig.SetupToken) {
				SendError(ctx, fasthttp.StatusForbidden, "a valid setup token is required to create the initial admin account")
				return
			}
			if payload.AuthConfig.AdminUserName == nil || payload.AuthConfig.AdminUserName.GetValue() == "" ||
				payload.AuthConfig.AdminPassword == nil || payload.AuthConfig.AdminPassword.GetValue() == "" || payload.AuthConfig.AdminPassword.ShouldPreserveStored() {
				SendError(ctx, fasthttp.StatusBadRequest, "auth username and password must be provided")
				return
			}
			if failures := getPasswordPolicyFailures(payload.AuthConfig.AdminPassword.GetValue()); len(failures) > 0 {
				SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("auth password must include %s", strings.Join(failures, ", ")))
				return
			}
			initialPasswordHash, err = encrypt.Hash(payload.AuthConfig.AdminPassword.GetValue())
			if err != nil {
				SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid auth password: %v", err))
				return
			}
		}
	}

	// Validate MCP auth-mode / OAuth2 server settings before any live mutation
	// below (drop-excess flag, MCP tool-manager reload, compat plugin reload,
	// in-memory MCP config). A late rejection would return 400 while runtime
	// state had already changed but DB persistence was skipped, diverging
	// in-memory, core, and DB state.

	// Validate the inbound MCP auth mode against the allowed enum
	// (config.schema.json is the source of truth: headers | both | oauth).
	switch payload.ClientConfig.MCPServerAuthMode {
	case "", configstoreTables.MCPServerAuthModeHeaders, configstoreTables.MCPServerAuthModeBoth, configstoreTables.MCPServerAuthModeOAuth:
		// valid; empty means the field was omitted from a partial update
	default:
		SendError(ctx, fasthttp.StatusBadRequest, "mcp_server_auth_mode must be one of: headers, both, oauth")
		return
	}

	// oauth2_server_config only applies when discovery is enabled (both | oauth).
	// Evaluate against the effective mode so a partial update that supplies only
	// the config cannot smuggle it in while the stored mode is headers.
	effectiveAuthMode := payload.ClientConfig.MCPServerAuthMode
	if effectiveAuthMode == "" {
		effectiveAuthMode = currentConfig.MCPServerAuthMode
	}
	// The config API redacts plain telemetry header values; a value sent back still redacted
	// keeps the stored one, as provider proxy and MCP credentials do.
	restoreRedactedTelemetryHeaders(payload.ClientConfig.OAuth2ServerConfig, currentConfig.OAuth2ServerConfig)
	// A redacted value that matched nothing (its collector's endpoint or the header's name
	// changed) would be saved as the credential itself, so it must be typed again.
	if endpoint, name, ok := unrestoredRedactedTelemetryHeader(payload.ClientConfig.OAuth2ServerConfig); ok {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("re-enter the value of the %s header for collector %s: a redacted value can only be kept as it is", name, endpoint))
		return
	}
	effectiveOAuth2Config := currentConfig.OAuth2ServerConfig
	if payload.ClientConfig.OAuth2ServerConfig != nil {
		effectiveOAuth2Config = payload.ClientConfig.OAuth2ServerConfig
		var previousRedirects []string
		if currentConfig.OAuth2ServerConfig != nil {
			previousRedirects = currentConfig.OAuth2ServerConfig.AllowedRedirectURIs
		}
		if isAuthBypassed(ctx) && !slices.Equal(previousRedirects, effectiveOAuth2Config.AllowedRedirectURIs) {
			SendError(ctx, fasthttp.StatusForbidden, "changing allowed_redirect_uris requires an authenticated admin session")
			return
		}
		// It decides where browsers carry the consent link, like a redirect URI.
		var previousBrowserBaseURL string
		if currentConfig.OAuth2ServerConfig != nil {
			previousBrowserBaseURL = currentConfig.OAuth2ServerConfig.BrowserBaseURL.GetValue()
		}
		if isAuthBypassed(ctx) && previousBrowserBaseURL != effectiveOAuth2Config.BrowserBaseURL.GetValue() {
			SendError(ctx, fasthttp.StatusForbidden, "changing browser_base_url requires an authenticated admin session")
			return
		}
		// Each one is an issuer every MCP client trusts.
		var previousIssuers []*schemas.SecretVar
		if currentConfig.OAuth2ServerConfig != nil {
			previousIssuers = currentConfig.OAuth2ServerConfig.AdditionalIssuerURLs
		}
		if isAuthBypassed(ctx) && !slices.Equal(secretVarValues(previousIssuers), secretVarValues(effectiveOAuth2Config.AdditionalIssuerURLs)) {
			SendError(ctx, fasthttp.StatusForbidden, "changing additional_issuer_urls requires an authenticated admin session")
			return
		}
		if isAuthBypassed(ctx) && clientGatewayTelemetryDestinationsChanged(currentConfig.OAuth2ServerConfig, effectiveOAuth2Config) {
			SendError(ctx, fasthttp.StatusForbidden, "changing client gateway telemetry destinations requires an authenticated admin session")
			return
		}
		if isAuthBypassed(ctx) && clientGatewayEnabled(currentConfig.OAuth2ServerConfig, effectiveOAuth2Config) {
			SendError(ctx, fasthttp.StatusForbidden, "enabling the client gateway requires an authenticated admin session")
			return
		}
		if isAuthBypassed(ctx) && clientGatewayManagedSettingsChanged(currentConfig.OAuth2ServerConfig, effectiveOAuth2Config) {
			SendError(ctx, fasthttp.StatusForbidden, "changing client gateway managed settings requires an authenticated admin session")
			return
		}
		if isAuthBypassed(ctx) && clientGatewayTelemetryDropAttributesChanged(currentConfig.OAuth2ServerConfig, effectiveOAuth2Config) {
			SendError(ctx, fasthttp.StatusForbidden, "changing client gateway telemetry drop_attributes requires an authenticated admin session")
			return
		}
		for _, uri := range effectiveOAuth2Config.AllowedRedirectURIs {
			if uri == configstoreTables.AllowAnyRedirectURI {
				continue
			}
			// Entries match exactly, so a partial pattern would silently match nothing.
			if strings.Contains(uri, "*") {
				SendError(ctx, fasthttp.StatusBadRequest, `allowed_redirect_uris supports only a bare "*" wildcard`)
				return
			}
			if !isAllowedRedirectScheme(uri) {
				SendError(ctx, fasthttp.StatusBadRequest, "allowed_redirect_uris contains an invalid callback URI")
				return
			}
		}
	}

	// disable_vk_identity only makes sense in oauth mode: in both mode virtual
	// keys can still authenticate via headers, so suppressing them in the consent
	// flow alone would be misleading. Evaluate the merged config so a partial
	// update that switches the mode away from oauth (without resending the config)
	// cannot leave a previously stored disable_vk_identity active.
	if effectiveOAuth2Config != nil &&
		effectiveOAuth2Config.DisableVKIdentity &&
		effectiveAuthMode != configstoreTables.MCPServerAuthModeOAuth {
		SendError(ctx, fasthttp.StatusBadRequest, "disable_vk_identity is only valid when mcp_server_auth_mode is oauth")
		return
	}

	// Client gateways derive every URL and token claim they issue from
	// issuer_url, independently of mcp_server_auth_mode, so they need one pinned
	// just as OAuth discovery does below. Evaluated on the merged config so a
	// partial update cannot clear the issuer while a gateway stays on.
	if effectiveOAuth2Config.AnyClientGatewayEnabled() &&
		(!effectiveOAuth2Config.IssuerURL.IsSet() || effectiveOAuth2Config.IssuerURL.GetValue() == "") {
		SendError(ctx, fasthttp.StatusBadRequest, "oauth2_server_config.issuer_url must be set to a non-empty value when a client gateway (oauth2_server_config.gateways) is enabled")
		return
	}
	if err := effectiveOAuth2Config.ValidateClientGateways(); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	// Enabling discovery without a pinned issuer_url would leave every issuer
	// reference (discovery documents, authorize redirect, JWT iss/aud) derived
	// from the unauthenticated, per-request Host header - reject the write here
	// rather than accepting it and requiring a restart to discover the
	// misconfiguration (validateClientConfig enforces the same invariant at
	// load time, for config.json and pre-existing DB rows).
	if (effectiveAuthMode == configstoreTables.MCPServerAuthModeOAuth || effectiveAuthMode == configstoreTables.MCPServerAuthModeBoth) &&
		(effectiveOAuth2Config == nil || !effectiveOAuth2Config.IssuerURL.IsSet() || effectiveOAuth2Config.IssuerURL.GetValue() == "") {
		SendError(ctx, fasthttp.StatusBadRequest, "oauth2_server_config.issuer_url must be set to a non-empty value when mcp_server_auth_mode is oauth or both")
		return
	}

	if err := configstore.ValidateOAuth2BrowserBaseURL(effectiveOAuth2Config); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}
	if err := configstore.ValidateOAuth2AdditionalIssuers(effectiveOAuth2Config); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	// Cap auth_code_ttl so a leaked one-time code can't stay valid for long.
	// This is an unconditional invariant on the stored value — enforced in every
	// mode (not just both | oauth), mirroring the load-time validateClientConfig
	// check — so a save can never persist a value that would then fail boot on the
	// next restart. A zero/omitted value falls back to the default at issuance and
	// is left alone here.
	if effectiveOAuth2Config != nil &&
		effectiveOAuth2Config.AuthCodeTTL > configstoreTables.MaxAuthCodeTTL {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("auth_code_ttl must not exceed %d seconds (15 minutes)", configstoreTables.MaxAuthCodeTTL))
		return
	}

	// The 'error' behavior rejects exactly the requests token_exchange
	// clients rely on (an identity token alongside a virtual key), so the
	// two settings are mutually exclusive — mirrored by the MCP client
	// create path rejecting token_exchange while it is 'error'. Checked up
	// front, alongside the other validations above: everything below this
	// point applies live in-memory mutations before the DB write at the end
	// of this handler, so a rejection here must happen before any of that
	// runs — otherwise a 400 would leave runtime state changed with nothing
	// persisted.
	if payload.ClientConfig.DualCredentialConflictBehavior == configstoreTables.DualCredentialConflictBehaviorError && h.store.MCPConfig != nil {
		for _, mcpClient := range h.store.MCPConfig.ClientConfigs {
			if mcpClient.AuthType == schemas.MCPAuthTypeTokenExchange {
				SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("dual_credential_conflict_behavior cannot be set to 'error' while MCP client %q uses auth_type 'token_exchange'; delete that client first or choose 'prefer_idp'/'prefer_vk'", mcpClient.Name))
				return
			}
		}
	}

	// Only an omitted field keeps the stored placement; an explicit "" or null is a supplied
	// value and must be one of the two placements like any other.
	if _, present := clientConfigFields["extra_fields_placement"]; present &&
		payload.ClientConfig.ExtraFieldsPlacement != configstoreTables.ExtraFieldsPlacementBody &&
		payload.ClientConfig.ExtraFieldsPlacement != configstoreTables.ExtraFieldsPlacementHeaders {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("extra_fields_placement must be 'body' or 'headers', got %q", payload.ClientConfig.ExtraFieldsPlacement))
		return
	}
	// The same for the entity access profile mode: only an omitted field keeps the stored mode.
	if _, present := clientConfigFields["entity_access_profile_mode"]; present &&
		payload.ClientConfig.EntityAccessProfileMode != configstoreTables.EntityAccessProfileModeUnion &&
		payload.ClientConfig.EntityAccessProfileMode != configstoreTables.EntityAccessProfileModeIntersect {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("entity_access_profile_mode must be 'union' or 'intersect', got %q", payload.ClientConfig.EntityAccessProfileMode))
		return
	}

	if err := validateMCPInstructionCaps(payload.ClientConfig.MCPMaxInstructionsPerClient, payload.ClientConfig.MCPMaxInstructionsTotal); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}
	if mb := payload.ClientConfig.MCPOpenAPIMaxSpecMB; mb < 0 || mb > maxMCPOpenAPISpecMB {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("mcp_openapi_max_spec_mb must be between 0 (the default, 32) and %d", maxMCPOpenAPISpecMB))
		return
	}
	if payload.ClientConfig.LogRetentionDays < 1 {
		logger.Warn("log_retention_days must be at least 1")
		SendError(ctx, fasthttp.StatusBadRequest, "log_retention_days must be at least 1")
		return
	}
	if _, present := clientConfigFields["proxy_log_retention_days"]; present && payload.ClientConfig.ProxyLogRetentionDays < 1 {
		logger.Warn("proxy_log_retention_days must be at least 1")
		SendError(ctx, fasthttp.StatusBadRequest, "proxy_log_retention_days must be at least 1")
		return
	}
	if _, present := clientConfigFields["proxy_stream_generate_retention_days"]; present && payload.ClientConfig.ProxyStreamGenerateRetentionDays < 1 {
		logger.Warn("proxy_stream_generate_retention_days must be at least 1")
		SendError(ctx, fasthttp.StatusBadRequest, "proxy_stream_generate_retention_days must be at least 1")
		return
	}
	if limits := payload.ClientConfig.MCPCodeModeLimits; limits != nil {
		if err := limits.Validate(); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
	}
	// Omitted keeps the current allowlist. It widens what the MCP OAuth chain
	// may reach, so only an authenticated admin may change it; resending the
	// current value (the dashboard saves the whole client config) is fine.
	_, allowlistSent := clientConfigFields["mcp_oauth_private_allowlist"]
	allowlistChanged := allowlistSent && !slices.Equal(payload.ClientConfig.MCPOAuthPrivateAllowlist, currentConfig.MCPOAuthPrivateAllowlist)
	if allowlistChanged {
		if isAuthBypassed(ctx) {
			SendError(ctx, fasthttp.StatusForbidden, "changing mcp_oauth_private_allowlist requires an authenticated admin session; enable dashboard authentication first")
			return
		}
		if _, err := network.ValidatePrivateTargetAllowlist(payload.ClientConfig.MCPOAuthPrivateAllowlist); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("mcp_oauth_private_allowlist: %v", err))
			return
		}
	}

	_, a2aAllowlistSent := clientConfigFields["a2a_private_allowlist"]
	a2aAllowlistChanged := a2aAllowlistSent && !slices.Equal(payload.ClientConfig.A2APrivateAllowlist, currentConfig.A2APrivateAllowlist)
	if a2aAllowlistChanged {
		if isAuthBypassed(ctx) {
			SendError(ctx, fasthttp.StatusForbidden, "changing a2a_private_allowlist requires an authenticated admin session; enable dashboard authentication first")
			return
		}
		if _, err := network.ValidatePrivateTargetAllowlist(payload.ClientConfig.A2APrivateAllowlist); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("a2a_private_allowlist: %v", err))
			return
		}
	}

	// Omitted keeps the stored tokenizer families. Validated here, before any live
	// mutation below, so a rejected name never leaves the runtime changed.
	_, tokenizersSent := clientConfigFields["usage_estimation_tokenizers"]
	var tokenizers []string
	if tokenizersSent {
		var err error
		if tokenizers, err = lib.NormalizeUsageEstimationTokenizers(payload.ClientConfig.UsageEstimationTokenizers); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
	}

	// Checked before any live change below. Omitted keeps the current cap, so a caller unaware of
	// the field never lifts it; "auto" lifts it.
	if err := setMCPProtocolCap("mcp_max_protocol_version", payload.ClientConfig.MCPMaxProtocolVersion, &updatedConfig.MCPMaxProtocolVersion); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}
	if err := setMCPProtocolCap("mcp_server_max_protocol_version", payload.ClientConfig.MCPServerMaxProtocolVersion, &updatedConfig.MCPServerMaxProtocolVersion); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}

	var restartReasons []string

	if payload.ClientConfig.DropExcessRequests != currentConfig.DropExcessRequests {
		h.configManager.UpdateDropExcessRequests(ctx, payload.ClientConfig.DropExcessRequests)
		updatedConfig.DropExcessRequests = payload.ClientConfig.DropExcessRequests
	}

	// No restart needed, and nothing is applied here: the reload after a successful
	// save hands the stored list to the client, so a rejected or failed request
	// leaves the runtime on the families it had.
	if tokenizersSent && !slices.Equal(tokenizers, currentConfig.UsageEstimationTokenizers) {
		updatedConfig.UsageEstimationTokenizers = tokenizers
	}

	if payload.ClientConfig.MCPCodeModeBindingLevel != "" {
		if payload.ClientConfig.MCPCodeModeBindingLevel != string(schemas.CodeModeBindingLevelServer) && payload.ClientConfig.MCPCodeModeBindingLevel != string(schemas.CodeModeBindingLevelTool) {
			logger.Warn("mcp_code_mode_binding_level must be 'server' or 'tool'")
			SendError(ctx, fasthttp.StatusBadRequest, "mcp_code_mode_binding_level must be 'server' or 'tool'")
			return
		}
	}

	shouldReloadMCPToolManagerConfig := false

	// Only process MCPAgentDepth if explicitly provided (> 0) and different from current
	if payload.ClientConfig.MCPAgentDepth > 0 && payload.ClientConfig.MCPAgentDepth != currentConfig.MCPAgentDepth {
		updatedConfig.MCPAgentDepth = payload.ClientConfig.MCPAgentDepth
		shouldReloadMCPToolManagerConfig = true
	}

	// Only process MCPToolExecutionTimeout if explicitly provided (> 0) and different from current
	if payload.ClientConfig.MCPToolExecutionTimeout > 0 && payload.ClientConfig.MCPToolExecutionTimeout != currentConfig.MCPToolExecutionTimeout {
		updatedConfig.MCPToolExecutionTimeout = payload.ClientConfig.MCPToolExecutionTimeout
		shouldReloadMCPToolManagerConfig = true
	}

	if payload.ClientConfig.MCPCodeModeBindingLevel != "" && payload.ClientConfig.MCPCodeModeBindingLevel != currentConfig.MCPCodeModeBindingLevel {
		updatedConfig.MCPCodeModeBindingLevel = payload.ClientConfig.MCPCodeModeBindingLevel
		shouldReloadMCPToolManagerConfig = true
	}

	if payload.ClientConfig.MCPDisableAutoToolInject != currentConfig.MCPDisableAutoToolInject {
		updatedConfig.MCPDisableAutoToolInject = payload.ClientConfig.MCPDisableAutoToolInject
		shouldReloadMCPToolManagerConfig = true
	}

	// Empty means "not supplied" rather than "off", so an update that omits the field
	// leaves the current mode alone instead of silently turning forwarding off.
	// 0 is a real value here — it selects the built-in default — so these compare against the
	// current value instead of using the > 0 guard the other numeric fields use.
	if payload.ClientConfig.MCPMaxInstructionsPerClient != currentConfig.MCPMaxInstructionsPerClient {
		updatedConfig.MCPMaxInstructionsPerClient = payload.ClientConfig.MCPMaxInstructionsPerClient
		shouldReloadMCPToolManagerConfig = true
	}
	if payload.ClientConfig.MCPMaxInstructionsTotal != currentConfig.MCPMaxInstructionsTotal {
		updatedConfig.MCPMaxInstructionsTotal = payload.ClientConfig.MCPMaxInstructionsTotal
		shouldReloadMCPToolManagerConfig = true
	}
	// Omitted limits keep the current ones; {} resets every limit to its default.
	if limits := payload.ClientConfig.MCPCodeModeLimits; limits != nil && (currentConfig.MCPCodeModeLimits == nil || *limits != *currentConfig.MCPCodeModeLimits) {
		updatedConfig.MCPCodeModeLimits = limits
		shouldReloadMCPToolManagerConfig = true
	}
	if err := validateGlobalToolSyncIntervalMinutes(payload.ClientConfig.MCPToolSyncInterval); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, err.Error())
		return
	}
	// 0 means the built-in default, so compare against the current value
	// instead of the > 0 guard used by other numeric fields.
	if payload.ClientConfig.MCPToolSyncInterval != currentConfig.MCPToolSyncInterval {
		updatedConfig.MCPToolSyncInterval = payload.ClientConfig.MCPToolSyncInterval
	}
	updatedConfig.MCPEnableTempTokenAuth = payload.ClientConfig.MCPEnableTempTokenAuth
	if allowlistChanged {
		updatedConfig.MCPOAuthPrivateAllowlist = payload.ClientConfig.MCPOAuthPrivateAllowlist
	}
	if a2aAllowlistChanged {
		updatedConfig.A2APrivateAllowlist = slices.Clone(payload.ClientConfig.A2APrivateAllowlist)
	}

	if !slices.Equal(payload.ClientConfig.PrometheusLabels, currentConfig.PrometheusLabels) {
		updatedConfig.PrometheusLabels = payload.ClientConfig.PrometheusLabels
		restartReasons = append(restartReasons, "Prometheus labels")
	}

	if !slices.Equal(payload.ClientConfig.AllowedOrigins, currentConfig.AllowedOrigins) {
		updatedConfig.AllowedOrigins = payload.ClientConfig.AllowedOrigins
		restartReasons = append(restartReasons, "Allowed origins")
	}

	if !slices.Equal(payload.ClientConfig.AllowedHeaders, currentConfig.AllowedHeaders) {
		updatedConfig.AllowedHeaders = payload.ClientConfig.AllowedHeaders
		restartReasons = append(restartReasons, "Allowed headers")
	}

	// Only update InitialPoolSize if explicitly provided (> 0) to avoid clearing stored value
	if payload.ClientConfig.InitialPoolSize > 0 {
		if payload.ClientConfig.InitialPoolSize != currentConfig.InitialPoolSize {
			restartReasons = append(restartReasons, "Initial pool size")
		}
		updatedConfig.InitialPoolSize = payload.ClientConfig.InitialPoolSize
	}

	if payload.ClientConfig.EnableLogging != nil {
		payloadLogging := *payload.ClientConfig.EnableLogging
		currentLogging := currentConfig.EnableLogging == nil || *currentConfig.EnableLogging
		if payloadLogging != currentLogging {
			restartReasons = append(restartReasons, "Logging changed")
		}
		updatedConfig.EnableLogging = payload.ClientConfig.EnableLogging
	}

	// No restart needed - logging plugin holds a live pointer to ClientConfig.DisableContentLogging,
	// and ReloadClientConfigFromConfigStore mutates the struct in place so the next request picks up the new value.
	updatedConfig.DisableContentLogging = payload.ClientConfig.DisableContentLogging
	updatedConfig.ContentLoggingOnError = payload.ClientConfig.ContentLoggingOnError
	// No restart needed - logging plugin holds a live pointer to ClientConfig.RetainContentInObjectStorage.
	updatedConfig.RetainContentInObjectStorage = payload.ClientConfig.RetainContentInObjectStorage
	updatedConfig.DisableDBPingsInHealth = payload.ClientConfig.DisableDBPingsInHealth
	// No restart needed - ReloadClientConfigFromConfigStore calls CorsMiddleware.UpdateConfig,
	// which atomically swaps in a fresh immutable snapshot carrying the new value.
	updatedConfig.DumpErrorsInConsoleLogs = payload.ClientConfig.DumpErrorsInConsoleLogs

	enforceAuthOnInference := currentConfig.EnforceAuthOnInference
	if payload.ClientConfig.HasInferenceAuthSetting() {
		enforceAuthOnInference = payload.ClientConfig.EnforceAuthOnInference
	} else if payload.AuthConfig != nil && payload.AuthConfig.IsEnabled && existingAuthConfig == nil {
		enforceAuthOnInference = true
	}
	updatedConfig.EnforceAuthOnInference = enforceAuthOnInference
	// Sync deprecated columns to match new field so they stay consistent in the DB
	updatedConfig.EnforceGovernanceHeader = enforceAuthOnInference
	updatedConfig.EnforceSCIMAuth = enforceAuthOnInference

	// Only update when explicitly provided to avoid clearing the stored default (prefer_idp).
	// The conflict-vs-token_exchange validation already ran up front, before
	// any live mutation.
	if payload.ClientConfig.DualCredentialConflictBehavior != "" {
		updatedConfig.DualCredentialConflictBehavior = payload.ClientConfig.DualCredentialConflictBehavior
	}

	// Copied only when sent (validated up front), so an omitted field keeps the stored placement.
	if _, present := clientConfigFields["safeguards_classifier"]; present {
		model := payload.ClientConfig.SafeguardsClassifier
		if !model.Valid() {
			SendError(ctx, fasthttp.StatusBadRequest, "classifier and reviewer each require a provider and model")
			return
		}
		updatedConfig.SafeguardsClassifier = model
	}
	if _, present := clientConfigFields["extra_fields_placement"]; present {
		updatedConfig.ExtraFieldsPlacement = payload.ClientConfig.ExtraFieldsPlacement
	}

	// Only update MaxRequestBodySizeMB if explicitly provided (> 0) to avoid clearing stored value
	if payload.ClientConfig.MaxRequestBodySizeMB > 0 {
		if payload.ClientConfig.MaxRequestBodySizeMB != currentConfig.MaxRequestBodySizeMB {
			restartReasons = append(restartReasons, "Max request body size")
		}
		updatedConfig.MaxRequestBodySizeMB = payload.ClientConfig.MaxRequestBodySizeMB
	}

	// Compat plugin reload is applied after the save below
	newCompat := payload.ClientConfig.Compat
	shouldReloadCompat := newCompat != currentConfig.Compat
	updatedConfig.Compat = newCompat
	// Only update MCP fields if explicitly provided (non-zero) to avoid clearing stored values
	if payload.ClientConfig.MCPAgentDepth > 0 {
		updatedConfig.MCPAgentDepth = payload.ClientConfig.MCPAgentDepth
	}
	if payload.ClientConfig.MCPToolExecutionTimeout > 0 {
		updatedConfig.MCPToolExecutionTimeout = payload.ClientConfig.MCPToolExecutionTimeout
	}
	// 0 is a valid value (the built-in default), so persist it when changed.
	if payload.ClientConfig.MCPToolSyncInterval != currentConfig.MCPToolSyncInterval {
		updatedConfig.MCPToolSyncInterval = payload.ClientConfig.MCPToolSyncInterval
	}
	// Only update MCPCodeModeBindingLevel if payload is non-empty to avoid clearing stored value
	if payload.ClientConfig.MCPCodeModeBindingLevel != "" {
		updatedConfig.MCPCodeModeBindingLevel = payload.ClientConfig.MCPCodeModeBindingLevel
	}

	// Only update AsyncJobResultTTL if explicitly provided (> 0) to avoid clearing stored value
	if payload.ClientConfig.AsyncJobResultTTL > 0 {
		updatedConfig.AsyncJobResultTTL = payload.ClientConfig.AsyncJobResultTTL
	}

	// RequiredHeaders changes only when sent, so a save from another settings page keeps the
	// header gate; null or [] clears it. No restart needed: the governance plugin reads it via pointer.
	if _, present := clientConfigFields["required_headers"]; present {
		updatedConfig.RequiredHeaders = payload.ClientConfig.RequiredHeaders
	}

	// Handle LoggingHeaders changes (no restart needed - logging plugin reads via pointer)
	updatedConfig.LoggingHeaders = payload.ClientConfig.LoggingHeaders
	updatedConfig.RedactSensitiveHeaders = payload.ClientConfig.RedactSensitiveHeaders

	// Handle WhitelistedRoutes changes (updated dynamically via AuthMiddleware)
	updatedConfig.WhitelistedRoutes = payload.ClientConfig.WhitelistedRoutes

	// Toggle whether deleted virtual keys should appear in logs filter data.
	updatedConfig.HideDeletedVirtualKeysInFilters = payload.ClientConfig.HideDeletedVirtualKeysInFilters

	// Request types hidden from log reads. No restart needed: the log routes read the
	// live client config on every request, and the filter-data cache keys on the list.
	updatedConfig.HiddenRequestTypes = lib.NormalizeHiddenRequestTypes(payload.ClientConfig.HiddenRequestTypes)

	// Toggle allowing per-request override for content storage and raw request/response storage
	updatedConfig.AllowPerRequestContentStorageOverride = payload.ClientConfig.AllowPerRequestContentStorageOverride

	// Toggle allowing per-request override for raw request/response exposure
	updatedConfig.AllowPerRequestRawOverride = payload.ClientConfig.AllowPerRequestRawOverride

	// Toggle allowing direct key bypass via x-bf-direct-key header
	updatedConfig.AllowDirectKeys = payload.ClientConfig.AllowDirectKeys
	// Read by the daily expired-key cleanup job from the store, so no restart is needed.
	updatedConfig.DeleteExpiredVirtualKeys = payload.ClientConfig.DeleteExpiredVirtualKeys
	// Copied only when sent: an omitted field unmarshals as the default (true), which would
	// re-enable ownership on a partial save. Readers pick the saved value up on the next request.
	if _, present := clientConfigFields["enforce_vk_object_ownership"]; present {
		updatedConfig.EnforceVKObjectOwnership = payload.ClientConfig.EnforceVKObjectOwnership
	}
	// Copied only when sent, so a partial save doesn't silently hand key lifecycle back to access profiles.
	if _, present := clientConfigFields["skip_access_profile_user_virtual_key_creation"]; present {
		updatedConfig.SkipAccessProfileUserVirtualKeyCreation = payload.ClientConfig.SkipAccessProfileUserVirtualKeyCreation
	}
	if _, present := clientConfigFields["skip_access_profile_user_virtual_key_deletion"]; present {
		updatedConfig.SkipAccessProfileUserVirtualKeyDeletion = payload.ClientConfig.SkipAccessProfileUserVirtualKeyDeletion
	}
	// Copied only when sent, so a partial save keeps the limit; 0 resets it to the default.
	// The next spec load reads it, so no reload is needed.
	if _, present := clientConfigFields["mcp_openapi_max_spec_mb"]; present {
		updatedConfig.MCPOpenAPIMaxSpecMB = payload.ClientConfig.MCPOpenAPIMaxSpecMB
	}
	// Copied only when sent (validated up front), so a partial save keeps the stored entity access profile mode.
	if _, present := clientConfigFields["entity_access_profile_mode"]; present {
		updatedConfig.EntityAccessProfileMode = payload.ClientConfig.EntityAccessProfileMode
	}

	// Rotation grace period; bounds validated up front. Copied unconditionally
	// so 0 clears a previously stored cooldown.
	updatedConfig.VKRotationCooldown = payload.ClientConfig.VKRotationCooldown

	// No restart needed - routing engine reads via pointer, change is effective immediately.
	if payload.ClientConfig.RoutingChainMaxDepth > 0 {
		updatedConfig.RoutingChainMaxDepth = payload.ClientConfig.RoutingChainMaxDepth
	}

	// Update external base URL for OAuth client redirect_uri (nil clears the override).
	// Validation is performed up front in this handler so a failure here cannot leave the process in a partial state.
	updatedConfig.MCPExternalClientURL = payload.ClientConfig.MCPExternalClientURL

	// Preserve the stored Agent Gateway URL when an older or partial client omits
	// the field. An explicit null still clears the override.
	if _, present := clientConfigFields["a2a_store_raw_request_response"]; present {
		updatedConfig.A2AStoreRawRequestResponse = payload.ClientConfig.A2AStoreRawRequestResponse
	}
	if _, present := clientConfigFields["mcp_client_metadata_url"]; present {
		updatedConfig.MCPClientMetadataURL = payload.ClientConfig.MCPClientMetadataURL
	}
	// Copied only when sent, so a partial save keeps them; an empty value or null restores the default.
	if _, present := clientConfigFields["mcp_oauth_client_name"]; present {
		updatedConfig.MCPOAuthClientName = payload.ClientConfig.MCPOAuthClientName
	}
	if _, present := clientConfigFields["mcp_oauth_client_uri"]; present {
		updatedConfig.MCPOAuthClientURI = payload.ClientConfig.MCPOAuthClientURI
	}
	if _, present := clientConfigFields["mcp_oauth_logo_uri"]; present {
		updatedConfig.MCPOAuthLogoURI = payload.ClientConfig.MCPOAuthLogoURI
	}
	if _, present := clientConfigFields["skills_external_client_url"]; present {
		updatedConfig.SkillsExternalClientURL = payload.ClientConfig.SkillsExternalClientURL
	}
	// No restart needed: the reload below applies the tags to later uploads.
	if objectStorageTagsSent {
		updatedConfig.ObjectStorageTags = payload.ClientConfig.ObjectStorageTags
	}
	if _, present := clientConfigFields["a2a_external_client_url"]; present {
		updatedConfig.A2AExternalClientURL = payload.ClientConfig.A2AExternalClientURL
	}
	// Copied only when sent, so a partial save keeps them; an empty value or null resets
	// each to its default. The reload that follows the save rebuilds /v1/mcp.
	if _, present := clientConfigFields["bifrost_url"]; present {
		updatedConfig.BifrostURL = payload.ClientConfig.BifrostURL
	}
	if _, present := clientConfigFields["bifrost_mcp_allow_writes"]; present {
		updatedConfig.BifrostMCPAllowWrites = payload.ClientConfig.BifrostMCPAllowWrites
	}

	// Only update each field when explicitly provided so partial /api/config
	// payloads do not clear stored values (matches the MCP field handling above).
	// The enum, disable_vk_identity, and auth_code_ttl validations for these
	// fields run up front (before any live mutation) so a rejection can't leave
	// runtime and DB state diverged.
	if payload.ClientConfig.MCPServerAuthMode != "" {
		updatedConfig.MCPServerAuthMode = payload.ClientConfig.MCPServerAuthMode
	}
	if payload.ClientConfig.OAuth2ServerConfig != nil {
		updatedConfig.OAuth2ServerConfig = payload.ClientConfig.OAuth2ServerConfig
	}

	// Handle HeaderFilterConfig changes
	if !headerFilterConfigEqual(payload.ClientConfig.HeaderFilterConfig, currentConfig.HeaderFilterConfig) {
		// Validate that no security headers are in the allowlist or denylist
		if err := validateHeaderFilterConfig(payload.ClientConfig.HeaderFilterConfig); err != nil {
			logger.Warn("invalid header filter config: %v", err)
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		updatedConfig.HeaderFilterConfig = payload.ClientConfig.HeaderFilterConfig
		if err := h.configManager.ReloadHeaderFilterConfig(ctx, payload.ClientConfig.HeaderFilterConfig); err != nil {
			logger.Warn("failed to reload header filter config: %v", err)
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to reload header filter config: %v", err))
			return
		}
	}

	updatedConfig.LogRetentionDays = payload.ClientConfig.LogRetentionDays
	if _, present := clientConfigFields["proxy_log_retention_days"]; present {
		updatedConfig.ProxyLogRetentionDays = payload.ClientConfig.ProxyLogRetentionDays
	} else if currentConfig.ProxyLogRetentionDays >= 1 {
		updatedConfig.ProxyLogRetentionDays = currentConfig.ProxyLogRetentionDays
	} else {
		updatedConfig.ProxyLogRetentionDays = 30
	}
	if _, present := clientConfigFields["proxy_stream_generate_retention_days"]; present {
		updatedConfig.ProxyStreamGenerateRetentionDays = payload.ClientConfig.ProxyStreamGenerateRetentionDays
	} else if currentConfig.ProxyStreamGenerateRetentionDays >= 1 {
		updatedConfig.ProxyStreamGenerateRetentionDays = currentConfig.ProxyStreamGenerateRetentionDays
	} else {
		updatedConfig.ProxyStreamGenerateRetentionDays = 30
	}

	if err := h.store.ConfigStore.UpdateClientConfig(ctx, updatedConfig); err != nil {
		logger.Warn("failed to save configuration: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to save configuration: %v", err))
		return
	}

	if shouldReloadCompat {
		compatCfg := &compat.Config{
			ConvertTextToChat:                   newCompat.ConvertTextToChat,
			ConvertChatToResponses:              newCompat.ConvertChatToResponses,
			ShouldDropParams:                    newCompat.ShouldDropParams,
			ShouldConvertParams:                 newCompat.ShouldConvertParams,
			AzureDeepseek:                       newCompat.AzureDeepseek,
			ForceReasoningOnlyModelsToResponses: newCompat.ForceReasoningOnlyModelsToResponses,
			ConvertDecisionToResponses:          newCompat.ConvertDecisionToResponses,
		}
		if err := h.configManager.ReloadPlugin(ctx, compat.PluginName, nil, compatCfg, nil, nil); err != nil {
			logger.Warn("failed to load compat plugin: %v", err)
			if rollbackErr := h.store.ConfigStore.UpdateClientConfig(ctx, currentConfig); rollbackErr != nil {
				logger.Error("failed to restore configuration after compat plugin reload failure, stored config now differs from the running gateway: %v", rollbackErr)
				SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to load compat plugin (%v) and the previous configuration could not be restored (%v); stored settings now differ from the running gateway, retry the save or restart", err, rollbackErr))
				return
			}
			SendError(ctx, 400, "Failed to load compat plugin")
			return
		}
	}

	// Apply the in-memory change only after persistence succeeds, copying
	// into the live struct (the same way ReloadClientConfigFromConfigStore
	// publishes) so every holder of the pointer observes it. Mu orders the
	// copy with readers such as the OAuth redirect policy check.
	h.store.Mu.Lock()
	*h.store.ClientConfig = *updatedConfig
	h.store.Mu.Unlock()
	// Recorded at the commit point: the reload, framework and auth steps below
	// can fail without undoing this write.
	lib.RecordAuditChange(ctx, "config.updated", "config", "client_config", "client_config", before, updatedConfig.Redacted())
	// Publish a saved allowlist change here rather than relying on the reload
	// below: if its store read fails, a removed host would stay reachable.
	if allowlistChanged {
		if err := lib.ApplyMCPOAuthPrivateAllowlist(updatedConfig.MCPOAuthPrivateAllowlist); err != nil {
			logger.Warn("failed to apply mcp_oauth_private_allowlist: %v", err)
		}
	}
	// Reloading client config from config store
	if err := h.configManager.ReloadClientConfigFromConfigStore(ctx); err != nil {
		logger.Warn("failed to reload client config from config store: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to reload client config from config store: %v", err))
		return
	}
	// MCP settings reach the runtime only once the save has persisted, so a
	// rejected or failed save never leaves them ahead of the database.
	// Reload MCP tool manager config with all current values in one call
	if shouldReloadMCPToolManagerConfig && h.store.MCPConfig != nil {
		if err := h.configManager.UpdateMCPToolManagerConfig(ctx, updatedConfig.MCPAgentDepth, updatedConfig.MCPToolExecutionTimeout, updatedConfig.MCPCodeModeBindingLevel, updatedConfig.MCPDisableAutoToolInject, updatedConfig.MCPMaxInstructionsPerClient, updatedConfig.MCPMaxInstructionsTotal, updatedConfig.MCPCodeModeLimits); err != nil {
			logger.Warn(fmt.Sprintf("failed to update mcp tool manager config: %v", err))
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to update mcp tool manager config: %v", err))
			return
		}
	}
	// Keep in-memory MCP config aligned with client-config-backed MCP settings.
	if h.store.MCPConfig != nil {
		if h.store.MCPConfig.ToolManagerConfig == nil {
			h.store.MCPConfig.ToolManagerConfig = &schemas.MCPToolManagerConfig{}
		}
		h.store.MCPConfig.ToolManagerConfig.MaxAgentDepth = updatedConfig.MCPAgentDepth
		h.store.MCPConfig.ToolManagerConfig.ToolExecutionTimeout = schemas.Duration(time.Duration(updatedConfig.MCPToolExecutionTimeout) * time.Second)
		h.store.MCPConfig.ToolManagerConfig.CodeModeBindingLevel = schemas.CodeModeBindingLevel(updatedConfig.MCPCodeModeBindingLevel)
		h.store.MCPConfig.ToolManagerConfig.DisableAutoToolInject = updatedConfig.MCPDisableAutoToolInject
		h.store.MCPConfig.ToolManagerConfig.MaxInstructionsPerClient = updatedConfig.MCPMaxInstructionsPerClient
		h.store.MCPConfig.ToolManagerConfig.MaxInstructionsTotal = updatedConfig.MCPMaxInstructionsTotal
		h.store.MCPConfig.ToolManagerConfig.CodeModeLimits = updatedConfig.MCPCodeModeLimits
		h.store.MCPConfig.ToolManagerConfig.OAuthPrivateAllowlist = updatedConfig.MCPOAuthPrivateAllowlist
	}

	// if framework config is nil, we will use the default pricing config
	if frameworkConfig == nil {
		frameworkConfig = &configstoreTables.TableFrameworkConfig{
			ID:                     0,
			PricingURL:             bifrost.Ptr(modelcatalog.DefaultPricingURL),
			PricingSyncInterval:    bifrost.Ptr(int64(modelcatalog.DefaultSyncInterval.Seconds())),
			ModelParametersURL:     bifrost.Ptr(modelcatalog.DefaultModelParametersURL),
			MCPLibraryURL:          bifrost.Ptr(modelcatalog.DefaultMCPLibraryURL),
			MCPLibrarySyncInterval: bifrost.Ptr(int64(modelcatalog.DefaultSyncInterval.Seconds())),
			LiveModelsSyncInterval: bifrost.Ptr(int64(modelcatalog.DefaultLiveModelsSyncInterval.Seconds())),
		}
	}
	// Handling individual nil cases
	if frameworkConfig.PricingURL == nil {
		frameworkConfig.PricingURL = bifrost.Ptr(modelcatalog.DefaultPricingURL)
	}
	if frameworkConfig.PricingSyncInterval == nil {
		frameworkConfig.PricingSyncInterval = bifrost.Ptr(int64(modelcatalog.DefaultSyncInterval.Seconds()))
	}
	if frameworkConfig.ModelParametersURL == nil {
		frameworkConfig.ModelParametersURL = bifrost.Ptr(modelcatalog.DefaultModelParametersURL)
	}
	if frameworkConfig.MCPLibraryURL == nil {
		frameworkConfig.MCPLibraryURL = bifrost.Ptr(modelcatalog.DefaultMCPLibraryURL)
	}
	if frameworkConfig.MCPLibrarySyncInterval == nil {
		frameworkConfig.MCPLibrarySyncInterval = bifrost.Ptr(int64(modelcatalog.DefaultSyncInterval.Seconds()))
	}
	if frameworkConfig.LiveModelsSyncInterval == nil {
		frameworkConfig.LiveModelsSyncInterval = bifrost.Ptr(int64(modelcatalog.DefaultLiveModelsSyncInterval.Seconds()))
	}
	// Updating framework config
	shouldReloadFrameworkConfig := false
	// URLs were already normalized and checked for accessibility above.
	if payload.FrameworkConfig.PricingURL != nil && *payload.FrameworkConfig.PricingURL != *frameworkConfig.PricingURL {
		frameworkConfig.PricingURL = payload.FrameworkConfig.PricingURL
		shouldReloadFrameworkConfig = true
	}
	if payload.FrameworkConfig.PricingSyncInterval != nil {
		syncInterval := int64(*payload.FrameworkConfig.PricingSyncInterval)
		if syncInterval != *frameworkConfig.PricingSyncInterval {
			frameworkConfig.PricingSyncInterval = &syncInterval
			shouldReloadFrameworkConfig = true
		}
	}
	if payload.FrameworkConfig.ModelParametersURL != nil && *payload.FrameworkConfig.ModelParametersURL != *frameworkConfig.ModelParametersURL {
		frameworkConfig.ModelParametersURL = payload.FrameworkConfig.ModelParametersURL
		shouldReloadFrameworkConfig = true
	}
	if payload.FrameworkConfig.MCPLibraryURL != nil {
		effectiveMCPLibraryURL := *payload.FrameworkConfig.MCPLibraryURL
		if effectiveMCPLibraryURL == "" {
			effectiveMCPLibraryURL = modelcatalog.DefaultMCPLibraryURL
		}
		if frameworkConfig.MCPLibraryURL == nil || effectiveMCPLibraryURL != *frameworkConfig.MCPLibraryURL {
			frameworkConfig.MCPLibraryURL = &effectiveMCPLibraryURL
			shouldReloadFrameworkConfig = true
		}
	}
	if payload.FrameworkConfig.MCPLibrarySyncInterval != nil {
		syncInterval := *payload.FrameworkConfig.MCPLibrarySyncInterval
		if frameworkConfig.MCPLibrarySyncInterval == nil || syncInterval != *frameworkConfig.MCPLibrarySyncInterval {
			frameworkConfig.MCPLibrarySyncInterval = &syncInterval
			shouldReloadFrameworkConfig = true
		}
	}
	if payload.FrameworkConfig.LiveModelsSyncInterval != nil {
		syncInterval := *payload.FrameworkConfig.LiveModelsSyncInterval
		if frameworkConfig.LiveModelsSyncInterval == nil || syncInterval != *frameworkConfig.LiveModelsSyncInterval {
			frameworkConfig.LiveModelsSyncInterval = &syncInterval
			shouldReloadFrameworkConfig = true
		}
	}
	// openapi_url is copied only when sent; empty clears it back to the build's
	// default spec. Validated up front; the reload below rebuilds /v1/mcp.
	if payload.FrameworkConfig.OpenAPIURL != nil {
		var next *string
		if trimmed := strings.TrimSpace(*payload.FrameworkConfig.OpenAPIURL); trimmed != "" {
			next = &trimmed
		}
		stored := ""
		if frameworkConfig.OpenAPIURL != nil {
			stored = strings.TrimSpace(*frameworkConfig.OpenAPIURL)
		}
		if (next == nil && stored != "") || (next != nil && *next != stored) {
			frameworkConfig.OpenAPIURL = next
			shouldReloadFrameworkConfig = true
		}
	}
	// Reload config if required
	if shouldReloadFrameworkConfig {
		var syncSeconds int64
		if frameworkConfig.PricingSyncInterval != nil {
			syncSeconds = *frameworkConfig.PricingSyncInterval
		} else {
			syncSeconds = int64(modelcatalog.DefaultSyncInterval.Seconds())
		}
		updatedFrameworkConfig := &framework.FrameworkConfig{
			Pricing: &modelcatalog.Config{
				PricingURL:             frameworkConfig.PricingURL,
				PricingSyncInterval:    &syncSeconds,
				ModelParametersURL:     frameworkConfig.ModelParametersURL,
				MCPLibraryURL:          frameworkConfig.MCPLibraryURL,
				MCPLibrarySyncInterval: frameworkConfig.MCPLibrarySyncInterval,
				LiveModelsSyncInterval: frameworkConfig.LiveModelsSyncInterval,
				OpenAPIURL:             frameworkConfig.OpenAPIURL,
			},
		}
		// Persist first so a failed store write leaves the runtime config
		// untouched and in step with the database.
		if err := h.store.ConfigStore.UpdateFrameworkConfig(ctx, frameworkConfig); err != nil {
			logger.Warn("failed to save framework configuration: %v", err)
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to save framework configuration: %v", err))
			return
		}
		// Publish the new config under the write lock: other request goroutines
		// read this pointer through LiveModelsSyncInterval and UpdateSyncConfig.
		// A whole new struct is swapped in rather than mutated in place, which is
		// what lets readers use the pointer after releasing the lock. Scoped to
		// the assignment alone — the reload below takes the read lock itself,
		// and sync.RWMutex is not reentrant.
		h.store.Mu.Lock()
		h.store.FrameworkConfig = updatedFrameworkConfig
		h.store.Mu.Unlock()
		// Reloading pricing manager
		h.configManager.UpdateSyncConfig(ctx)
	}
	// Checking auth config and trying to update if required
	if payload.AuthConfig != nil {
		authConfig := existingAuthConfig

		// Check if auth config has changed
		authChanged := false
		if authConfig == nil {
			// No existing config, any enabled state is a change
			if payload.AuthConfig.IsEnabled {
				authChanged = true
			}
		} else {
			// Compare with existing config using value comparison (not pointer comparison)
			// Password is considered changed when it was intentionally submitted —
			// ShouldPreserveStored() returns false for both plain values and secret refs.
			passwordChanged := payload.AuthConfig.AdminPassword != nil &&
				!payload.AuthConfig.AdminPassword.ShouldPreserveStored()
			usernameChanged := payload.AuthConfig.AdminUserName != nil &&
				!payload.AuthConfig.AdminUserName.Equals(authConfig.AdminUserName)
			if payload.AuthConfig.IsEnabled != authConfig.IsEnabled ||
				usernameChanged ||
				passwordChanged {
				authChanged = true
			}
		}

		if payload.AuthConfig.IsEnabled {
			// Initialize nil pointers to empty SecretVar to prevent nil-pointer dereference
			if payload.AuthConfig.AdminUserName == nil {
				payload.AuthConfig.AdminUserName = &schemas.SecretVar{}
			}
			if payload.AuthConfig.AdminPassword == nil {
				payload.AuthConfig.AdminPassword = &schemas.SecretVar{}
			}

			// Validate env variables are set if referenced
			if payload.AuthConfig.AdminUserName.IsFromSecret() && payload.AuthConfig.AdminUserName.GetValue() == "" {
				SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("external reference %s for admin_username resolved to an empty value", payload.AuthConfig.AdminUserName.GetRawRef()))
				return
			}
			if payload.AuthConfig.AdminPassword.IsFromSecret() && payload.AuthConfig.AdminPassword.GetValue() == "" {
				SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("external reference %s for admin_password resolved to an empty value", payload.AuthConfig.AdminPassword.GetRawRef()))
				return
			}

			if authConfig == nil && (payload.AuthConfig.AdminUserName.GetValue() == "" || payload.AuthConfig.AdminPassword.GetValue() == "") {
				SendError(ctx, fasthttp.StatusBadRequest, "auth username and password must be provided")
				return
			}

			// Creating the very first admin account is the one config write this
			// endpoint allows while genuinely unauthenticated (no admin exists yet to
			// authenticate as). Require the operator-configured setup token (config.json
			// setup_token or BIFROST_SETUP_TOKEN env var) so that action can't be taken by
			// an unauthenticated network caller racing the real operator to a freshly
			// exposed instance.
			if authConfig == nil && !isSetupTokenAuthenticated(ctx) && !h.configManager.ValidateSetupToken(payload.AuthConfig.SetupToken) {
				SendError(ctx, fasthttp.StatusForbidden, "a valid setup token is required to create the initial admin account; configure setup_token in config.json (or the BIFROST_SETUP_TOKEN env var) and pass it in this request")
				return
			}
			// Stored credentials with auth switched off: the caller was admitted without any
			// credential check, so switching auth back on (or replacing the credentials in
			// the same request) must first prove control of the instance.
			if authConfig != nil && isAuthBypassed(ctx) && !h.verifyStoredAdminCredential(ctx, authConfig, payload.AuthConfig) {
				return
			}
			// Fetching current Auth config
			if payload.AuthConfig.AdminUserName.GetValue() != "" {
				if payload.AuthConfig.AdminPassword.ShouldPreserveStored() {
					if authConfig == nil || authConfig.AdminPassword.GetValue() == "" {
						SendError(ctx, fasthttp.StatusBadRequest, "auth password must be provided")
						return
					}
					// Assuming that password hasn't been changed
					payload.AuthConfig.AdminPassword = authConfig.AdminPassword
				} else {
					hashed, ok := h.hashAdminPassword(ctx, payload.AuthConfig.AdminPassword)
					if !ok {
						return
					}
					// First-time setup pre-hashed the password while validating the request
					// (initialPasswordHash); reuse that hash rather than computing a second one.
					if initialPasswordHash != "" {
						hashed.Val = initialPasswordHash
					}
					payload.AuthConfig.AdminPassword = hashed
				}
			}
			// Save auth config - this handles both first-time creation and updates
			err = h.configManager.UpdateAuthConfig(ctx, &payload.AuthConfig.AuthConfig)
			if err != nil {
				logger.Warn("failed to update auth config: %v", err)
				SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to update auth config: %v", err))
				return
			}
		} else if authConfig != nil {
			// Auth is being disabled (or kept disabled) over an existing config - preserve the
			// credentials that were not resubmitted and update the disabled state.
			passwordReplaced := !payload.AuthConfig.AdminPassword.ShouldPreserveStored()
			if !passwordReplaced {
				payload.AuthConfig.AdminPassword = authConfig.AdminPassword
			}
			if payload.AuthConfig.AdminUserName == nil || payload.AuthConfig.AdminUserName.GetValue() == "" {
				payload.AuthConfig.AdminUserName = authConfig.AdminUserName
			}
			// Replacing the stored credentials while auth stays off is the same exposure as
			// re-enabling with new ones, so it needs the same proof of control.
			credentialsReplaced := passwordReplaced || !payload.AuthConfig.AdminUserName.Equals(authConfig.AdminUserName)
			if credentialsReplaced && isAuthBypassed(ctx) && !h.verifyStoredAdminCredential(ctx, authConfig, payload.AuthConfig) {
				return
			}
			if passwordReplaced {
				hashed, ok := h.hashAdminPassword(ctx, payload.AuthConfig.AdminPassword)
				if !ok {
					return
				}
				payload.AuthConfig.AdminPassword = hashed
			}
			err = h.configManager.UpdateAuthConfig(ctx, &payload.AuthConfig.AuthConfig)
			if err != nil {
				logger.Warn("failed to update auth config: %v", err)
				SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to update auth config: %v", err))
				return
			}
		}

		// Flush all existing sessions if auth details have been changed
		if authChanged {
			if err := h.store.ConfigStore.FlushSessions(ctx); err != nil {
				logger.Warn("updated auth config but failed to flush existing sessions, please restart the server: %v", err)
				SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("updated auth config but failed to flush existing sessions, please restart the server: %v", err))
				return
			}
		}
		// Note: AuthMiddleware is updated via ServerCallbacks.UpdateAuthConfig (handled by BifrostHTTPServer)
	}

	// Set restart required flag if any restart-requiring configs changed
	if len(restartReasons) > 0 {
		reason := fmt.Sprintf("%s settings have been updated. A restart is required for changes to take full effect.", strings.Join(restartReasons, ", "))
		if err := h.store.ConfigStore.SetRestartRequiredConfig(ctx, &configstoreTables.RestartRequiredConfig{
			Required: true,
			Reason:   reason,
		}); err != nil {
			logger.Warn("failed to set restart required config: %v", err)
		}
	}

	ctx.SetStatusCode(fasthttp.StatusOK)
	SendJSON(ctx, map[string]any{
		"status":  "success",
		"message": "configuration updated successfully",
	})
}

// forceSyncPricing triggers an immediate pricing sync and resets the pricing sync timer
func (h *ConfigHandler) forceSyncPricing(ctx *fasthttp.RequestCtx) {
	if h.store.ConfigStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "config store not available")
		return
	}

	if err := h.configManager.ForceReloadPricing(ctx); err != nil {
		logger.Warn("failed to force pricing sync: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to force pricing sync: %v", err))
		return
	}
	lib.RecordAuditChange(ctx, "pricing.synced", "pricing", "pricing", "Pricing", nil, map[string]any{"forced": true})

	ctx.SetStatusCode(fasthttp.StatusOK)
	SendJSON(ctx, map[string]any{
		"status":  "success",
		"message": "pricing synced successfully",
	})
}

// rebuildPricing deletes all pricing and model parameter rows and re-seeds
// them from the configured datasheets, then resets the pricing sync timer
func (h *ConfigHandler) rebuildPricing(ctx *fasthttp.RequestCtx) {
	if h.store.ConfigStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "config store not available")
		return
	}

	if err := h.configManager.RebuildPricing(ctx); err != nil {
		logger.Warn("failed to rebuild pricing catalog: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to rebuild pricing catalog: %v", err))
		return
	}

	ctx.SetStatusCode(fasthttp.StatusOK)
	SendJSON(ctx, map[string]any{
		"status":  "success",
		"message": "pricing catalog rebuilt successfully",
	})
}

// getProxyConfig handles GET /api/proxy-config - Get the current proxy configuration
func (h *ConfigHandler) getProxyConfig(ctx *fasthttp.RequestCtx) {
	if h.store.ConfigStore == nil {
		SendError(ctx, fasthttp.StatusServiceUnavailable, "config store not available")
		return
	}
	proxyConfig, err := h.store.ConfigStore.GetProxyConfig(ctx)
	if err != nil {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get proxy config: %v", err))
		return
	}
	if proxyConfig == nil {
		// Return default empty config
		SendJSON(ctx, configstoreTables.GlobalProxyConfig{
			Enabled: false,
			Type:    network.GlobalProxyTypeHTTP,
		})
		return
	}
	// Redact password if present
	if proxyConfig.Password != "" {
		proxyConfig.Password = "<redacted>"
	}
	proxyConfig.URL = lib.RedactProxyURLPassword(proxyConfig.URL)
	SendJSON(ctx, proxyConfig)
}

// updateProxyConfig handles PUT /api/proxy-config - Update the proxy configuration
func (h *ConfigHandler) updateProxyConfig(ctx *fasthttp.RequestCtx) {
	if h.store.ConfigStore == nil {
		SendError(ctx, fasthttp.StatusInternalServerError, "config store not initialized")
		return
	}

	var payload configstoreTables.GlobalProxyConfig
	if err := json.Unmarshal(ctx.PostBody(), &payload); err != nil {
		SendError(ctx, fasthttp.StatusBadRequest, "Invalid request payload")
		return
	}
	// The settings form trims what it validates; store what the dialer will parse.
	payload.URL = strings.TrimSpace(payload.URL)
	// GET redacts a password in the URL, and the settings page sends back what it got:
	// restore the stored one before the URL is compared or validated.
	if strings.Contains(payload.URL, lib.RedactedProxyURLPassword) {
		existingConfig, err := h.store.ConfigStore.GetProxyConfig(ctx)
		if err != nil && !errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get existing proxy config: %v", err))
			return
		}
		stored := ""
		if existingConfig != nil {
			stored = existingConfig.URL
		}
		payload.URL = lib.RestoreProxyURLPassword(payload.URL, stored)
	}

	// Under the fail-open bypass (dashboard auth disabled/unconfigured), refuse to point the
	// global proxy somewhere new or to stop verifying its TLS: either lets whoever runs the
	// proxy read the provider credentials of every proxied request.
	if isAuthBypassed(ctx) {
		existingConfig, err := h.store.ConfigStore.GetProxyConfig(ctx)
		if err != nil && !errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get existing proxy config: %v", err))
			return
		}
		if changed := globalProxyInterceptionChanges(existingConfig, payload); len(changed) > 0 {
			SendError(ctx, fasthttp.StatusForbidden, fmt.Sprintf("Changing the global proxy (%s) requires an authenticated admin session; dashboard auth is currently disabled or unconfigured. Enable dashboard authentication first.", strings.Join(changed, ", ")))
			return
		}
	}

	// Validate proxy config
	if payload.Enabled {
		// Validate proxy type. http and socks5 have dialers in the HTTP client
		// factory and the provider stacks (network.DialViaProxy); tcp has none.
		switch payload.Type {
		case network.GlobalProxyTypeHTTP, network.GlobalProxyTypeSOCKS5:
		case network.GlobalProxyTypeTCP:
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("proxy type %s is not yet supported", payload.Type))
			return
		default:
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("invalid proxy type: %s", payload.Type))
			return
		}

		// Validate URL is provided when enabled
		if payload.URL == "" {
			SendError(ctx, fasthttp.StatusBadRequest, "proxy URL is required when proxy is enabled")
			return
		}

		proxyURL, err := lib.ValidateGlobalProxyURL(payload.Type, payload.URL)
		if err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, err.Error())
			return
		}
		// Every proxied request carries its provider credentials to this host, so the
		// proxy URL follows the same destination rule as a provider base URL. Private
		// and loopback hosts stay allowed (a self-hosted egress proxy is the normal
		// setup); link-local and unspecified addresses never are. The rule is about
		// the host, so it is checked the same way whatever the proxy scheme.
		if err := bifrost.ValidateExternalURL("http://"+proxyURL.Host, true); err != nil {
			SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("Invalid proxy URL: %v", err))
			return
		}

		// Validate timeout if provided
		if payload.Timeout < 0 {
			SendError(ctx, fasthttp.StatusBadRequest, "proxy timeout must be non-negative")
			return
		}
	}

	// A proxy CA that is not a PEM certificate would be ignored by every client that
	// should trust it, and proxied TLS would then fail with no hint why.
	if strings.TrimSpace(payload.CACertPEM) != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(payload.CACertPEM)) {
		SendError(ctx, fasthttp.StatusBadRequest, "proxy ca_cert_pem holds no valid PEM certificate")
		return
	}

	// Handle password - if it's "<redacted>", keep the existing password
	if payload.Password == "<redacted>" {
		existingConfig, err := h.store.ConfigStore.GetProxyConfig(ctx)
		if err != nil && !errors.Is(err, configstore.ErrNotFound) {
			SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get existing proxy config: %v", err))
			return
		}
		if existingConfig != nil {
			payload.Password = existingConfig.Password
		} else {
			payload.Password = ""
		}
	}

	existingProxyConfig, err := h.store.ConfigStore.GetProxyConfig(ctx)
	if err != nil && !errors.Is(err, configstore.ErrNotFound) {
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get existing proxy config: %v", err))
		return
	}
	before := auditProxyConfig(existingProxyConfig)
	// Save proxy config
	if err := h.store.ConfigStore.UpdateProxyConfig(ctx, &payload); err != nil {
		logger.Warn("failed to save proxy configuration: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to save proxy configuration: %v", err))
		return
	}
	// Recorded once saved: the reload below can fail without undoing the write.
	lib.RecordAuditChange(ctx, "proxy_config.updated", "proxy_config", "proxy_config", "proxy_config", before, auditProxyConfig(&payload))

	// Pulling the proxy config from the config store
	newProxyConfig, err := h.store.ConfigStore.GetProxyConfig(ctx)
	if err != nil {
		logger.Warn("failed to get proxy config from store: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to get proxy config from store: %v", err))
		return
	}
	if newProxyConfig == nil {
		newProxyConfig = &configstoreTables.GlobalProxyConfig{
			Enabled:       false,
			Type:          network.GlobalProxyTypeHTTP,
			URL:           "",
			Username:      "",
			Password:      "",
			NoProxy:       "",
			Timeout:       0,
			SkipTLSVerify: false,
		}
	}

	// Reload proxy config in the server
	if err := h.configManager.ReloadProxyConfig(ctx, newProxyConfig); err != nil {
		logger.Warn("failed to reload proxy config: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to reload proxy config: %v", err))
		return
	}

	// Set restart required flag for proxy config changes
	if err := h.store.ConfigStore.SetRestartRequiredConfig(ctx, &configstoreTables.RestartRequiredConfig{
		Required: true,
		Reason:   "Proxy configuration has been updated. A restart is required for all changes to take full effect.",
	}); err != nil {
		logger.Warn("failed to set restart required config: %v", err)
	}

	ctx.SetStatusCode(fasthttp.StatusOK)
	SendJSON(ctx, map[string]any{
		"status":  "success",
		"message": "proxy configuration updated successfully",
	})
}

// headerFilterConfigEqual compares two GlobalHeaderFilterConfig for equality
func headerFilterConfigEqual(a, b *configstoreTables.GlobalHeaderFilterConfig) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return slices.Equal(a.Allowlist, b.Allowlist) && slices.Equal(a.Denylist, b.Denylist)
}

// validateHeaderFilterConfig validates that no exact security header names are in the allowlist or denylist
// and that wildcard patterns use valid syntax (only trailing * is supported).
// Wildcard patterns that would match security headers are allowed because security headers
// are unconditionally stripped at runtime regardless of configuration.
// Returns an error if any exact security headers are found or patterns are invalid.
func validateHeaderFilterConfig(config *configstoreTables.GlobalHeaderFilterConfig) error {
	if config == nil {
		return nil
	}

	// Validate pattern syntax and normalize entries (trim, lowercase, drop empties)
	filteredAllow := config.Allowlist[:0]
	for _, header := range config.Allowlist {
		h := strings.ToLower(strings.TrimSpace(header))
		if h == "" {
			continue
		}
		if idx := strings.Index(h, "*"); idx != -1 && idx != len(h)-1 {
			return fmt.Errorf("invalid pattern %q: wildcard (*) is only supported at the end of a pattern", h)
		}
		filteredAllow = append(filteredAllow, h)
	}
	config.Allowlist = filteredAllow
	filteredDeny := config.Denylist[:0]
	for _, header := range config.Denylist {
		h := strings.ToLower(strings.TrimSpace(header))
		if h == "" {
			continue
		}
		if idx := strings.Index(h, "*"); idx != -1 && idx != len(h)-1 {
			return fmt.Errorf("invalid pattern %q: wildcard (*) is only supported at the end of a pattern", h)
		}
		filteredDeny = append(filteredDeny, h)
	}
	config.Denylist = filteredDeny

	var foundSecurityHeaders []string

	// Check allowlist for exact security header names.
	// Wildcard patterns are allowed — security headers are always stripped at runtime
	// unconditionally in ctx.go, regardless of allowlist/denylist configuration.
	for _, header := range config.Allowlist {
		headerLower := strings.ToLower(strings.TrimSpace(header))
		if strings.Contains(headerLower, "*") {
			continue
		}
		if slices.Contains(securityHeaders, headerLower) {
			foundSecurityHeaders = append(foundSecurityHeaders, headerLower)
		}
	}

	// Check denylist for exact security header names.
	for _, header := range config.Denylist {
		headerLower := strings.ToLower(strings.TrimSpace(header))
		if strings.Contains(headerLower, "*") {
			continue
		}
		if slices.Contains(securityHeaders, headerLower) && !slices.Contains(foundSecurityHeaders, headerLower) {
			foundSecurityHeaders = append(foundSecurityHeaders, headerLower)
		}
	}

	if len(foundSecurityHeaders) > 0 {
		return fmt.Errorf("the following headers are not allowed to be configured: %s. These headers are security headers and are always blocked", strings.Join(foundSecurityHeaders, ", "))
	}

	return nil
}

// checkURLAccessibilityDialContext is the dial function checkURLAccessibility's
// HTTP client uses. Overridable in tests that need to reach a loopback-bound
// httptest.Server; production code must never reassign it.
var checkURLAccessibilityDialContext = network.SSRFSafeDialContext(10 * time.Second)

// errURLNotReachable is the only failure checkURLAccessibility reports for a
// URL that could not be fetched, whatever the cause.
var errURLNotReachable = errors.New("url is not reachable")

// sameAsStoredURL reports whether a framework URL in a config save equals the
// stored one. Such a URL needs no accessibility check: it was set in
// config.json, where file:// and private hosts are allowed, or it passed the
// check when it was first saved over the API.
func sameAsStoredURL(submitted string, stored *string) bool {
	return stored != nil && *stored == submitted
}

// errFileURLOverAPI is returned for a file:// URL supplied over the API.
var errFileURLOverAPI = errors.New("file:// URLs can only be configured in config.json, not over the API")

// checkURLAccessibility verifies that a datasheet or catalog URL supplied over
// the API is an http(s) URL that answers 200 OK.
//
// file:// URLs are refused here. They are an operator feature for values set
// in config.json (air-gapped deployments; see
// docs/deployment-guides/how-to/airgapped.mdx), where whoever writes the file
// already has the host's filesystem. Accepting one from an API caller would let
// that caller name any path on the host for the catalog loaders to read.
//
// This runs against an admin-supplied URL, and no documented deployment points
// these at a private-network HTTP(S) target, so private/link-local/CGNAT
// addresses are rejected outright: both the save-time hostname check
// (ValidateExternalURL) and the actual dial are guarded, since a save-time-only
// check leaves a DNS-rebinding window, and the dial guard applies to every
// redirect hop. A failed fetch reports only errURLNotReachable: the transport
// error names the address that was dialed and, for a non-HTTP service, quotes
// the bytes it could not parse, which would turn this endpoint into a
// port-scan and banner oracle for anyone who can call it. That detail is
// useful to the operator, so it goes to the server log only.
func checkURLAccessibility(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if strings.EqualFold(parsed.Scheme, "file") {
		return errFileURLOverAPI
	}
	if err := bifrost.ValidateExternalURL(rawURL, false); err != nil {
		return fmt.Errorf("URL validation failed: %w", err)
	}
	client := &http.Client{
		Timeout: 60 * time.Second,
		// The global proxy when it is enabled for API traffic, else the environment's:
		// the sync that follows a successful check uses the same. A direct dial keeps
		// the public-only check; a proxied request dials only the proxy, which may be
		// on a private address, and goes to the host ValidateExternalURL just checked.
		Transport: &network.ProxyAwareTransport{
			Proxy:    network.DefaultProxyFunc(network.ClientPurposeAPI),
			Direct:   &http.Transport{DialContext: checkURLAccessibilityDialContext},
			ViaProxy: &http.Transport{Proxy: network.DefaultProxyFunc(network.ClientPurposeAPI), DialContext: network.PrivateNetworkDialContext(10 * time.Second)},
		},
		// The operator validated this URL, not wherever it redirects: a redirect
		// is returned as-is and fails the 200 check below instead of being followed.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		// Log the host and the underlying transport error only: the full URL
		// can carry userinfo or query secrets, and *url.Error echoes it back.
		logErr := err
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			logErr = urlErr.Err
		}
		logger.Warn(fmt.Sprintf("URL accessibility check failed for host %s: %v", parsed.Hostname(), logErr))
		return errURLNotReachable
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		logger.Debug("url accessibility check for host %s returned HTTP %d", parsed.Hostname(), resp.StatusCode)
		return errURLNotReachable
	}
	return nil
}

// validateGlobalToolSyncIntervalMinutes checks a client-config
// mcp_tool_sync_interval: 0 means the built-in default, negatives are
// rejected, and the ceiling is the minutes->Duration overflow edge shared
// with the per-client tool_sync_interval (maxToolSyncIntervalMinutes), since
// the stored minutes are multiplied by time.Minute on every reload.
func validateGlobalToolSyncIntervalMinutes(minutes int) error {
	if minutes < 0 {
		return fmt.Errorf("mcp_tool_sync_interval must be 0 (use the default) or a positive number of minutes")
	}
	if int64(minutes) > maxToolSyncIntervalMinutes {
		return fmt.Errorf("mcp_tool_sync_interval must be at most %d minutes", maxToolSyncIntervalMinutes)
	}
	return nil
}

// maxMCPOpenAPISpecMB bounds mcp_openapi_max_spec_mb; see configstore.MaxMCPOpenAPISpecMB.
const maxMCPOpenAPISpecMB = configstore.MaxMCPOpenAPISpecMB

// validateMCPInstructionCaps rejects bounds that cannot hold: a negative value, or a per-client
// cap larger than the total it must fit inside. 0 means "use the built-in default" for either.
// maxInstructionCapBytes bounds both caps: far above any real server, far below prompt bloat.
const maxInstructionCapBytes = 1 << 20

func validateMCPInstructionCaps(perClient, total int) error {
	if perClient < 0 || total < 0 {
		return fmt.Errorf("mcp_max_instructions_per_client and mcp_max_instructions_total must not be negative")
	}
	if perClient > maxInstructionCapBytes || total > maxInstructionCapBytes {
		return fmt.Errorf("mcp_max_instructions_per_client and mcp_max_instructions_total must not exceed %d bytes", maxInstructionCapBytes)
	}
	// Both set only: a 0 means "default", which the aggregator clamps rather than rejects.
	if perClient > 0 && total > 0 && perClient > total {
		return fmt.Errorf("mcp_max_instructions_per_client (%d) must not exceed mcp_max_instructions_total (%d)", perClient, total)
	}
	return nil
}

// hashAdminPassword applies the password policy to a newly submitted admin password and
// returns its hash, keeping env/vault reference metadata so the stored value still records
// where the password came from. On failure it sends the response and returns false.
func (h *ConfigHandler) hashAdminPassword(ctx *fasthttp.RequestCtx, password *schemas.SecretVar) (*schemas.SecretVar, bool) {
	if failures := getPasswordPolicyFailures(password.GetValue()); len(failures) > 0 {
		SendError(ctx, fasthttp.StatusBadRequest, fmt.Sprintf("auth password must include %s", strings.Join(failures, ", ")))
		return nil, false
	}
	hashed, err := encrypt.Hash(password.GetValue())
	if err != nil {
		logger.Warn("failed to hash password: %v", err)
		SendError(ctx, fasthttp.StatusInternalServerError, fmt.Sprintf("failed to hash password: %v", err))
		return nil, false
	}
	if password.IsFromSecret() {
		sv := *password
		sv.Val = hashed
		return &sv, true
	}
	return &schemas.SecretVar{Val: hashed}, true
}

// verifyStoredAdminCredential authorizes an auth_config change made while dashboard auth is
// disabled but admin credentials are stored. Such a request reached the handler without any
// credential check (BifrostContextKeyAuthBypassed), so switching auth back on or replacing
// the stored credentials must prove control of the instance: either current_password matches
// the stored admin password, or setup_token matches the operator-configured setup token
// (which, unlike the first-admin gate, stays valid for the life of the process). Without that
// proof anyone who can reach the port could install their own admin account. On failure it
// sends the 403 and returns false.
func (h *ConfigHandler) verifyStoredAdminCredential(ctx *fasthttp.RequestCtx, stored *configstore.AuthConfig, payload *authConfigWithSetupToken) bool {
	if payload.CurrentPassword != "" && stored.AdminPassword != nil {
		if ok, err := encrypt.CompareHash(stored.AdminPassword.GetValue(), payload.CurrentPassword); err == nil && ok {
			return true
		}
	}
	if payload.SetupToken != "" && h.configManager.ValidateConfiguredSetupToken(payload.SetupToken) {
		return true
	}
	SendError(ctx, fasthttp.StatusForbidden, "dashboard auth is disabled but an admin account exists; re-enabling it or changing the admin credentials requires current_password (the stored admin password) or a valid setup_token")
	return false
}

// globalProxyInterceptionChanges returns the global proxy settings next adds or changes,
// relative to old (nil when none is stored), that widen who can read proxied traffic: a new
// proxy URL or TLS verification turned off. Keeping the stored URL while editing other fields,
// disabling the proxy, or turning verification back on is not reported.
func globalProxyInterceptionChanges(old *configstoreTables.GlobalProxyConfig, next configstoreTables.GlobalProxyConfig) []string {
	var prev configstoreTables.GlobalProxyConfig
	if old != nil {
		prev = *old
	}
	var changed []string
	if next.URL != "" && next.URL != prev.URL {
		changed = append(changed, "url")
	}
	if next.SkipTLSVerify && !prev.SkipTLSVerify {
		changed = append(changed, "skip_tls_verify")
	}
	// The type picks the dialer, so the same URL under another type is another proxy
	// protocol (a bare host:port takes its scheme from the type, and no type dials as http).
	if (prev.Type != "" || prev.URL != "") && effectiveGlobalProxyType(next.Type) != effectiveGlobalProxyType(prev.Type) {
		changed = append(changed, "type")
	}
	// The proxy CA is trusted for targets reached through the proxy, so a new one lets
	// the proxy sign provider certificates. Removing it only narrows trust.
	if ca := strings.TrimSpace(next.CACertPEM); ca != "" && ca != strings.TrimSpace(prev.CACertPEM) {
		changed = append(changed, "ca_cert_pem")
	}
	return changed
}

// effectiveGlobalProxyType is the type the dialer uses: an empty type dials as http.
func effectiveGlobalProxyType(t network.GlobalProxyType) network.GlobalProxyType {
	if t == "" {
		return network.GlobalProxyTypeHTTP
	}
	return t
}

// setMCPProtocolCap validates v and stores it in dst; "" leaves dst as it is.
func setMCPProtocolCap(field, v string, dst *string) error {
	if v == "" {
		return nil
	}
	if err := schemas.ValidateMCPMaxProtocolVersion(field, v); err != nil {
		return err
	}
	*dst = v
	return nil
}

// clientGatewayEnabled reports whether the save switches the client gateway on. Switching it
// off needs no admin session, as pausing telemetry does not.
func clientGatewayEnabled(before, after *configstoreTables.OAuth2ServerConfig) bool {
	b, a := before.ClaudeCodeGateway(), after.ClaudeCodeGateway()
	return a != nil && a.Enabled && (b == nil || !b.Enabled)
}

// clientGatewayManagedSettingsChanged reports whether the managed settings pushed to every
// signed-in client change.
func clientGatewayManagedSettingsChanged(before, after *configstoreTables.OAuth2ServerConfig) bool {
	var b, a map[string]any
	if g := before.ClaudeCodeGateway(); g != nil {
		b = g.ManagedSettings
	}
	if g := after.ClaudeCodeGateway(); g != nil {
		a = g.ManagedSettings
	}
	bj, _ := json.Marshal(b)
	aj, _ := json.Marshal(a)
	return !bytes.Equal(bj, aj)
}

// clientGatewayTelemetryDropAttributesChanged reports whether the attributes dropped before
// forwarding change; removing one would start forwarding it.
func clientGatewayTelemetryDropAttributesChanged(before, after *configstoreTables.OAuth2ServerConfig) bool {
	return !slices.Equal(clientGatewayTelemetryDropAttributes(before), clientGatewayTelemetryDropAttributes(after))
}

func clientGatewayTelemetryDropAttributes(c *configstoreTables.OAuth2ServerConfig) []string {
	g := c.ClaudeCodeGateway()
	if g == nil || g.Telemetry == nil {
		return nil
	}
	return g.Telemetry.DropAttributes
}

// clientGatewayTelemetryDestinationsChanged reports whether the Claude Code telemetry
// destinations differ: any endpoint or header whose value, reference or type changed.
func clientGatewayTelemetryDestinationsChanged(before, after *configstoreTables.OAuth2ServerConfig) bool {
	b, a := clientGatewayTelemetryDestinations(before), clientGatewayTelemetryDestinations(after)
	if len(b) != len(a) {
		return true
	}
	for i := range b {
		if !b[i].Endpoint.Equals(a[i].Endpoint) || len(b[i].Headers) != len(a[i].Headers) {
			return true
		}
		for name, v := range b[i].Headers {
			if w, ok := a[i].Headers[name]; !ok || !v.Equals(w) {
				return true
			}
		}
	}
	return false
}

// restoreRedactedTelemetryHeaders puts the stored value back for each telemetry header sent
// back exactly as GET /api/config redacted it. Headers are matched by their collector's
// endpoint and name, not position, so removing a collector cannot shift a secret onto another.
func restoreRedactedTelemetryHeaders(next, stored *configstoreTables.OAuth2ServerConfig) {
	storedDests := clientGatewayTelemetryDestinations(stored)
	if len(storedDests) == 0 {
		return
	}
	redactedDests := clientGatewayTelemetryDestinations(stored.Redacted())
	nextDests := clientGatewayTelemetryDestinations(next)
	matches := func(d configstoreTables.ClientGatewayTelemetryDestination, i int) bool {
		return d.Endpoint.Equals(storedDests[i].Endpoint) || d.Endpoint.Equals(redactedDests[i].Endpoint)
	}
	for _, d := range nextDests {
		// Only an endpoint listed once on both sides identifies its collector; otherwise the
		// placeholder stays and the save is refused rather than guessing which secret is meant.
		match, storedCount, nextCount := -1, 0, 0
		for i := range storedDests {
			if matches(d, i) {
				match = i
				storedCount++
			}
		}
		for _, other := range nextDests {
			if other.Endpoint.Equals(d.Endpoint) {
				nextCount++
			}
		}
		if storedCount != 1 || nextCount != 1 {
			continue
		}
		for name, v := range d.Headers {
			if v.IsMaskedPlaceholder() && v.Equals(redactedDests[match].Headers[name]) {
				d.Headers[name] = storedDests[match].Headers[name]
			}
		}
	}
}

// unrestoredRedactedTelemetryHeader reports a telemetry header still holding a redaction
// placeholder after restoreRedactedTelemetryHeaders, with its collector's endpoint.
func unrestoredRedactedTelemetryHeader(c *configstoreTables.OAuth2ServerConfig) (endpoint, name string, ok bool) {
	for _, d := range clientGatewayTelemetryDestinations(c) {
		for n, v := range d.Headers {
			if v.IsMaskedPlaceholder() {
				if d.Endpoint.IsFromSecret() {
					return d.Endpoint.GetRawRef(), n, true
				}
				return d.Endpoint.GetValue(), n, true
			}
		}
	}
	return "", "", false
}

func clientGatewayTelemetryDestinations(c *configstoreTables.OAuth2ServerConfig) []configstoreTables.ClientGatewayTelemetryDestination {
	cc := c.ClaudeCodeGateway()
	if cc == nil || cc.Telemetry == nil {
		return nil
	}
	return cc.Telemetry.Destinations
}
