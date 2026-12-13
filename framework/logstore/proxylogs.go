package logstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/maximhq/bifrost/framework/queryscope"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ProxyLog records one request or tunnel session handled under the Antigravity proxy scope
// (/antigravity, /antigravity/chat, /antigravity/proxy, or HTTP_PROXY / HTTPS_PROXY),
// including full LLM observability fields so Proxy Dashboard maintains 1-to-1 parity with LLM Logs
// while keeping /antigravity isolated from the standard logs table.
type ProxyLog struct {
	ID              string    `gorm:"type:varchar(255);primaryKey" json:"id"`
	Timestamp       time.Time `gorm:"index:idx_proxy_logs_scope_ts,priority:2;index:idx_proxy_logs_status_ts,priority:2;index:idx_proxy_logs_disp_ts,priority:2;index:idx_proxy_logs_chan_ts,priority:2;index:idx_proxy_logs_domain_ts,priority:2;not null" json:"timestamp"`
	CreatedAt       time.Time `gorm:"index:idx_proxy_logs_created_at;not null" json:"created_at"`
	ProxyScope      string    `gorm:"type:varchar(64);index:idx_proxy_logs_scope_ts,priority:1;default:'antigravity';not null" json:"proxy_scope"`
	EntryChannel    string    `gorm:"type:varchar(32);index:idx_proxy_logs_chan_ts,priority:1;not null" json:"entry_channel"`
	HTTPMethod      string    `gorm:"type:varchar(16);index:idx_proxy_logs_method;not null" json:"http_method"`
	TargetDomain    string    `gorm:"type:varchar(255);index:idx_proxy_logs_domain_ts,priority:1;not null" json:"target_domain"`
	EndpointPath    string    `gorm:"type:text;not null" json:"endpoint_path"`
	RawQuery        string    `gorm:"type:text" json:"raw_query,omitempty"`
	Disposition     string    `gorm:"type:varchar(32);index:idx_proxy_logs_disp_ts,priority:1;not null" json:"disposition"`
	Status          string    `gorm:"type:varchar(32);index:idx_proxy_logs_status_ts,priority:1;not null" json:"status"`
	StatusCode      int       `gorm:"index:idx_proxy_logs_status_code" json:"status_code"`
	Stream          bool      `gorm:"default:false" json:"stream"`
	Latency         *float64  `gorm:"index:idx_proxy_logs_latency" json:"latency,omitempty"`
	BytesIn         int64     `gorm:"default:0" json:"bytes_in"`
	BytesOut        int64     `gorm:"default:0" json:"bytes_out"`
	Provider        string    `gorm:"type:varchar(255);index:idx_proxy_logs_provider" json:"provider,omitempty"`
	Model           string    `gorm:"type:varchar(255);index:idx_proxy_logs_model" json:"model,omitempty"`
	MatchedRuleID   *string   `gorm:"type:varchar(255);index:idx_proxy_logs_matched_rule_id" json:"matched_rule_id,omitempty"`
	MatchedRuleName *string   `gorm:"type:varchar(255)" json:"matched_rule_name,omitempty"`
	BlockRuleID     *string   `gorm:"type:varchar(255);index:idx_proxy_logs_block_rule_id" json:"block_rule_id,omitempty"`
	BlockRuleName   *string   `gorm:"type:varchar(255)" json:"block_rule_name,omitempty"`
	BlockAction     *string   `gorm:"type:varchar(32)" json:"block_action,omitempty"`
	LinkedLogID     *string   `gorm:"type:varchar(255);index:idx_proxy_logs_linked_log_id" json:"linked_log_id,omitempty"`
	UserAgent       *string   `gorm:"type:text" json:"user_agent,omitempty"`
	ClientIP        *string   `gorm:"type:varchar(45)" json:"client_ip,omitempty"`
	VirtualKeyID    *string   `gorm:"type:varchar(255);index:idx_proxy_logs_virtual_key_id" json:"virtual_key_id,omitempty"`
	VirtualKeyName  *string   `gorm:"type:varchar(255)" json:"virtual_key_name,omitempty"`
	RequestHeaders  *string   `gorm:"type:text" json:"-"`
	OutgoingHeaders *string   `gorm:"type:text" json:"-"`
	RequestBody     *string   `gorm:"type:text" json:"request_body,omitempty"`
	ResponseBody    *string   `gorm:"type:text" json:"response_body,omitempty"`
	ErrorMessage    *string   `gorm:"type:text" json:"error_message,omitempty"`
	ContentHidden   bool      `gorm:"default:false" json:"content_hidden"`

	// LLM Observability parity fields
	ObjectType             string   `gorm:"type:varchar(255);index:idx_proxy_logs_object_type" json:"object_type,omitempty"`
	IsPassthrough          bool     `gorm:"default:false" json:"is_passthrough,omitempty"`
	Alias                  *string  `gorm:"type:varchar(255);index:idx_proxy_logs_alias" json:"alias,omitempty"`
	ServedModel            *string  `gorm:"type:varchar(255)" json:"served_model,omitempty"`
	ParentRequestID        *string  `gorm:"type:varchar(255);index:idx_proxy_logs_parent_req_id" json:"parent_request_id,omitempty"`
	FallbackIndex          int      `gorm:"default:0" json:"fallback_index,omitempty"`
	NumberOfRetries        int      `gorm:"default:0" json:"number_of_retries,omitempty"`
	SelectedKeyID          *string  `gorm:"type:varchar(255);index:idx_proxy_logs_selected_key_id" json:"selected_key_id,omitempty"`
	SelectedKeyName        *string  `gorm:"type:varchar(255)" json:"selected_key_name,omitempty"`
	RoutingRuleID          *string  `gorm:"type:varchar(255);index:idx_proxy_logs_routing_rule_id" json:"routing_rule_id,omitempty"`
	RoutingRuleName        *string  `gorm:"type:varchar(255)" json:"routing_rule_name,omitempty"`
	ModelRouterID          *string  `gorm:"type:varchar(255)" json:"model_router_id,omitempty"`
	ModelRouterName        *string  `gorm:"type:varchar(255)" json:"model_router_name,omitempty"`
	RoutingEnginesUsedStr  *string  `gorm:"type:varchar(255);column:routing_engines_used" json:"-"`
	ComplexityTier         *string  `gorm:"type:varchar(64)" json:"complexity_tier,omitempty"`
	ComplexityMechanism    *string  `gorm:"type:varchar(64)" json:"complexity_mechanism,omitempty"`
	App                    *string  `gorm:"type:varchar(255);index:idx_proxy_logs_app" json:"app,omitempty"`
	SessionID              *string  `gorm:"type:varchar(255);index:idx_proxy_logs_session_id" json:"session_id,omitempty"`
	AgentCorrelationID     *string  `gorm:"type:varchar(255)" json:"agent_correlation_id,omitempty"`
	InputHistory           string   `gorm:"type:text" json:"-"`
	ResponsesInputHistory  string   `gorm:"type:text" json:"-"`
	OutputMessage          string   `gorm:"type:text" json:"-"`
	ResponsesOutput        string   `gorm:"type:text" json:"-"`
	Params                 string   `gorm:"type:text" json:"-"`
	Tools                  string   `gorm:"type:text" json:"-"`
	ToolCalls              string   `gorm:"type:text" json:"-"`
	ToolCallNamesStr       *string  `gorm:"type:text;column:tool_call_names" json:"-"`
	StopReason             *string  `gorm:"type:varchar(64);index:idx_proxy_logs_stop_reason" json:"stop_reason,omitempty"`
	TokenUsage             string   `gorm:"type:text" json:"-"`
	PromptTokens           int      `gorm:"default:0" json:"prompt_tokens,omitempty"`
	CompletionTokens       int      `gorm:"default:0" json:"completion_tokens,omitempty"`
	TotalTokens            int      `gorm:"default:0;index:idx_proxy_logs_total_tokens" json:"total_tokens,omitempty"`
	CachedReadTokens       int      `gorm:"default:0" json:"cached_read_tokens,omitempty"`
	Cost                   *float64 `gorm:"index:idx_proxy_logs_cost" json:"cost,omitempty"`
	InputCost              float64  `gorm:"default:0" json:"input_cost,omitempty"`
	OutputCost             float64  `gorm:"default:0" json:"output_cost,omitempty"`
	AdditionalCost         float64  `gorm:"default:0" json:"additional_cost,omitempty"`
	UpstreamLatency        *float64 `json:"upstream_latency,omitempty"`
	OverheadLatency        *float64 `json:"overhead_latency,omitempty"`
	CacheDebug             string   `gorm:"type:text" json:"-"`
	GuardrailDebug         string   `gorm:"type:text" json:"-"`
	RoutingMetadata        string   `gorm:"type:text" json:"-"`
	Metadata               string   `gorm:"type:text" json:"-"`
	PluginLogs             string   `gorm:"type:text" json:"plugin_logs,omitempty"`
	ErrorDetails           string   `gorm:"type:text" json:"-"`
	ContentSummary         string   `gorm:"type:text" json:"content_summary,omitempty"`
	RawRequest             string   `gorm:"type:text" json:"raw_request,omitempty"`
	RawResponse            string   `gorm:"type:text" json:"raw_response,omitempty"`
	IsLargePayloadRequest  bool     `gorm:"default:false" json:"is_large_payload_request,omitempty"`
	IsLargePayloadResponse bool     `gorm:"default:false" json:"is_large_payload_response,omitempty"`
	HasObject              bool     `gorm:"default:false" json:"has_object,omitempty"`

	// Virtual / parsed read-write fields
	RequestHeadersParsed        map[string]string                       `gorm:"-" json:"request_headers,omitempty"`
	OutgoingHeadersParsed       map[string]string                       `gorm:"-" json:"outgoing_headers,omitempty"`
	RoutingEnginesUsed          []string                                `gorm:"-" json:"routing_engines_used,omitempty"`
	InputHistoryParsed          []schemas.ChatMessage                   `gorm:"-" json:"input_history,omitempty"`
	ResponsesInputHistoryParsed []schemas.ResponsesMessage              `gorm:"-" json:"responses_input_history,omitempty"`
	OutputMessageParsed         *schemas.ChatMessage                    `gorm:"-" json:"output_message,omitempty"`
	ResponsesOutputParsed       []schemas.ResponsesMessage              `gorm:"-" json:"responses_output,omitempty"`
	ParamsParsed                interface{}                             `gorm:"-" json:"params,omitempty"`
	ToolsParsed                 []schemas.ChatTool                      `gorm:"-" json:"tools,omitempty"`
	ToolCallsParsed             []schemas.ChatAssistantMessageToolCall  `gorm:"-" json:"tool_calls,omitempty"`
	ToolCallNames               []string                                `gorm:"-" json:"tool_call_names,omitempty"`
	TokenUsageParsed            *schemas.BifrostLLMUsage                `gorm:"-" json:"token_usage,omitempty"`
	CacheDebugParsed            *schemas.BifrostCacheMetadata           `gorm:"-" json:"cache_debug,omitempty"`
	GuardrailDebugParsed        *schemas.BifrostGuardrailMetadata       `gorm:"-" json:"guardrail_debug,omitempty"`
	RoutingMetadataParsed       *schemas.BifrostRoutingMetadata         `gorm:"-" json:"routing_metadata,omitempty"`
	MetadataParsed              map[string]interface{}                  `gorm:"-" json:"metadata,omitempty"`
	ErrorDetailsParsed          *schemas.BifrostError                   `gorm:"-" json:"error_details,omitempty"`
	CostBreakdown               *schemas.BifrostCost                    `gorm:"-" json:"cost_breakdown,omitempty"`
	ChildCount                  int                                     `gorm:"-" json:"child_count,omitempty"`
	ChildrenCost                float64                                 `gorm:"-" json:"children_cost,omitempty"`
	ChildrenTokens              int                                     `gorm:"-" json:"children_tokens,omitempty"`

	// preExtractedStatRecord holds an LLMStatRecord built before HybridLogStore
	// strips payload columns so transactional stat sync retains full metadata.
	preExtractedStatRecord *LLMStatRecord
}

func (ProxyLog) TableName() string { return "proxy_logs" }

func (l *ProxyLog) BeforeCreate(_ *gorm.DB) error {
	now := time.Now().UTC()
	if l.Timestamp.IsZero() {
		l.Timestamp = now
	}
	if l.CreatedAt.IsZero() {
		l.CreatedAt = now
	}
	if l.ProxyScope == "" {
		l.ProxyScope = "antigravity"
	}
	return l.SerializeFields()
}

func (l *ProxyLog) AfterFind(_ *gorm.DB) error {
	return l.DeserializeFields()
}

func marshalProxyField(v any, out *string) error {
	b, err := sonic.Marshal(v)
	if err != nil {
		return err
	}
	*out = string(b)
	return nil
}

func (l *ProxyLog) SerializeFields() error {
	if l.RequestHeadersParsed != nil {
		var encoded string
		if err := marshalProxyField(l.RequestHeadersParsed, &encoded); err != nil {
			return err
		}
		l.RequestHeaders = &encoded
	}
	if l.OutgoingHeadersParsed != nil {
		var encoded string
		if err := marshalProxyField(l.OutgoingHeadersParsed, &encoded); err != nil {
			return err
		}
		l.OutgoingHeaders = &encoded
	}
	if len(l.RoutingEnginesUsed) > 0 {
		s := strings.Join(l.RoutingEnginesUsed, ",")
		l.RoutingEnginesUsedStr = &s
	} else {
		l.RoutingEnginesUsedStr = nil
	}
	if joined := joinToolCallNames(l.ToolCallNames); joined != "" {
		l.ToolCallNamesStr = &joined
	} else {
		l.ToolCallNamesStr = nil
	}
	if len(l.InputHistoryParsed) > 0 {
		if err := marshalProxyField(l.InputHistoryParsed, &l.InputHistory); err != nil {
			return err
		}
	}
	if len(l.ResponsesInputHistoryParsed) > 0 {
		if err := marshalProxyField(l.ResponsesInputHistoryParsed, &l.ResponsesInputHistory); err != nil {
			return err
		}
	}
	if l.OutputMessageParsed != nil {
		if err := marshalProxyField(l.OutputMessageParsed, &l.OutputMessage); err != nil {
			return err
		}
	}
	if len(l.ResponsesOutputParsed) > 0 {
		if err := marshalProxyField(l.ResponsesOutputParsed, &l.ResponsesOutput); err != nil {
			return err
		}
	}
	if l.ParamsParsed != nil {
		if err := marshalProxyField(l.ParamsParsed, &l.Params); err != nil {
			return err
		}
	}
	if len(l.ToolsParsed) > 0 {
		if err := marshalProxyField(l.ToolsParsed, &l.Tools); err != nil {
			return err
		}
	}
	if len(l.ToolCallsParsed) > 0 {
		if err := marshalProxyField(l.ToolCallsParsed, &l.ToolCalls); err != nil {
			return err
		}
	}
	if l.TokenUsageParsed != nil {
		if err := marshalProxyField(l.TokenUsageParsed, &l.TokenUsage); err != nil {
			return err
		}
		l.PromptTokens = l.TokenUsageParsed.PromptTokens
		l.CompletionTokens = l.TokenUsageParsed.CompletionTokens
		l.TotalTokens = l.TokenUsageParsed.TotalTokens
		if l.TokenUsageParsed.PromptTokensDetails != nil {
			l.CachedReadTokens = l.TokenUsageParsed.PromptTokensDetails.CachedReadTokens
		}
	}
	if l.CacheDebugParsed != nil {
		if err := marshalProxyField(l.CacheDebugParsed, &l.CacheDebug); err != nil {
			return err
		}
	}
	if l.GuardrailDebugParsed != nil {
		if err := marshalProxyField(l.GuardrailDebugParsed, &l.GuardrailDebug); err != nil {
			return err
		}
	}
	if l.RoutingMetadataParsed != nil {
		if err := marshalProxyField(l.RoutingMetadataParsed, &l.RoutingMetadata); err != nil {
			return err
		}
	}
	if l.MetadataParsed != nil {
		if err := marshalProxyField(l.MetadataParsed, &l.Metadata); err != nil {
			return err
		}
	}
	if l.ErrorDetailsParsed != nil {
		if err := marshalProxyField(l.ErrorDetailsParsed, &l.ErrorDetails); err != nil {
			return err
		}
	}
	return nil
}

func (l *ProxyLog) DeserializeFields() error {
	if l.RequestHeaders != nil && *l.RequestHeaders != "" {
		if err := sonic.Unmarshal([]byte(*l.RequestHeaders), &l.RequestHeadersParsed); err != nil {
			l.RequestHeadersParsed = nil
		}
	}
	if l.OutgoingHeaders != nil && *l.OutgoingHeaders != "" {
		if err := sonic.Unmarshal([]byte(*l.OutgoingHeaders), &l.OutgoingHeadersParsed); err != nil {
			l.OutgoingHeadersParsed = nil
		}
	}
	if l.RoutingEnginesUsedStr != nil && *l.RoutingEnginesUsedStr != "" {
		l.RoutingEnginesUsed = strings.Split(*l.RoutingEnginesUsedStr, ",")
	}
	if l.ToolCallNamesStr != nil && *l.ToolCallNamesStr != "" {
		l.ToolCallNames = strings.Split(*l.ToolCallNamesStr, ",")
	}
	if l.InputHistory != "" {
		if err := sonic.Unmarshal([]byte(l.InputHistory), &l.InputHistoryParsed); err != nil {
			l.InputHistoryParsed = nil
		}
	}
	if l.ResponsesInputHistory != "" {
		if err := sonic.Unmarshal([]byte(l.ResponsesInputHistory), &l.ResponsesInputHistoryParsed); err != nil {
			l.ResponsesInputHistoryParsed = nil
		}
	}
	if l.OutputMessage != "" {
		var msg schemas.ChatMessage
		if err := sonic.Unmarshal([]byte(l.OutputMessage), &msg); err == nil {
			l.OutputMessageParsed = &msg
		}
	}
	if l.ResponsesOutput != "" {
		if err := sonic.Unmarshal([]byte(l.ResponsesOutput), &l.ResponsesOutputParsed); err != nil {
			l.ResponsesOutputParsed = nil
		}
	}
	if l.Params != "" {
		var p interface{}
		if err := sonic.Unmarshal([]byte(l.Params), &p); err == nil {
			l.ParamsParsed = p
		}
	}
	if l.Tools != "" {
		if err := sonic.Unmarshal([]byte(l.Tools), &l.ToolsParsed); err != nil {
			l.ToolsParsed = nil
		}
	}
	if l.ToolCalls != "" {
		if err := sonic.Unmarshal([]byte(l.ToolCalls), &l.ToolCallsParsed); err != nil {
			l.ToolCallsParsed = nil
		}
	}
	if l.TokenUsage != "" {
		var u schemas.BifrostLLMUsage
		if err := sonic.Unmarshal([]byte(l.TokenUsage), &u); err == nil {
			l.TokenUsageParsed = &u
		}
	} else if l.TotalTokens > 0 || l.PromptTokens > 0 || l.CompletionTokens > 0 {
		u := &schemas.BifrostLLMUsage{
			PromptTokens:     l.PromptTokens,
			CompletionTokens: l.CompletionTokens,
			TotalTokens:      l.TotalTokens,
		}
		if l.CachedReadTokens > 0 {
			u.PromptTokensDetails = &schemas.ChatPromptTokensDetails{CachedReadTokens: l.CachedReadTokens}
		}
		l.TokenUsageParsed = u
	}
	if l.CacheDebug != "" {
		var c schemas.BifrostCacheMetadata
		if err := sonic.Unmarshal([]byte(l.CacheDebug), &c); err == nil {
			l.CacheDebugParsed = &c
		}
	}
	if l.GuardrailDebug != "" {
		var g schemas.BifrostGuardrailMetadata
		if err := sonic.Unmarshal([]byte(l.GuardrailDebug), &g); err == nil {
			l.GuardrailDebugParsed = &g
		}
	}
	if l.RoutingMetadata != "" {
		var rm schemas.BifrostRoutingMetadata
		if err := sonic.Unmarshal([]byte(l.RoutingMetadata), &rm); err == nil {
			l.RoutingMetadataParsed = &rm
		}
	}
	if l.Metadata != "" {
		var m map[string]interface{}
		if err := sonic.Unmarshal([]byte(l.Metadata), &m); err == nil {
			l.MetadataParsed = m
		}
	}
	if l.ErrorDetails != "" {
		var ed schemas.BifrostError
		if err := sonic.Unmarshal([]byte(l.ErrorDetails), &ed); err == nil {
			l.ErrorDetailsParsed = &ed
		}
	}
	if l.Cost != nil {
		l.CostBreakdown = &schemas.BifrostCost{
			TotalCost:  *l.Cost,
			InputCost:  l.InputCost,
			OutputCost: l.OutputCost,
		}
	}
	return nil
}

// ProxyLogFilters narrows a proxy_logs query.
type ProxyLogFilters struct {
	ProxyScope           string              `json:"proxy_scope,omitempty"`
	Status               []string            `json:"status,omitempty"`
	Dispositions         []string            `json:"dispositions,omitempty"`
	EntryChannels        []string            `json:"entry_channels,omitempty"`
	TargetDomains        []string            `json:"target_domains,omitempty"`
	HTTPMethods          []string            `json:"http_methods,omitempty"`
	EndpointPath         string              `json:"endpoint_path,omitempty"`
	Search               string              `json:"search,omitempty"`
	ContentSearch        string              `json:"content_search,omitempty"`
	RequestID            string              `json:"request_id,omitempty"`
	ParentRequestID      string              `json:"parent_request_id,omitempty"`
	RootsOnly            bool                `json:"roots_only,omitempty"`
	BlockRuleIDs         []string            `json:"block_rule_ids,omitempty"`
	MatchedRuleIDs       []string            `json:"matched_rule_ids,omitempty"`
	Providers            []string            `json:"providers,omitempty"`
	Models               []string            `json:"models,omitempty"`
	Aliases              []string            `json:"aliases,omitempty"`
	Objects              []string            `json:"objects,omitempty"`
	SelectedKeyIDs       []string            `json:"selected_key_ids,omitempty"`
	VirtualKeyIDs        []string            `json:"virtual_key_ids,omitempty"`
	RoutingRuleIDs       []string            `json:"routing_rule_ids,omitempty"`
	ModelRouterIDs       []string            `json:"model_router_ids,omitempty"`
	RoutingEngineUsed    []string            `json:"routing_engine_used,omitempty"`
	Apps                 []string            `json:"apps,omitempty"`
	UserAgents           []string            `json:"user_agents,omitempty"`
	StopReasons          []string            `json:"stop_reasons,omitempty"`
	ToolCallNames        []string            `json:"tool_call_names,omitempty"`
	ComplexityTiers      []string            `json:"complexity_tiers,omitempty"`
	ComplexityMechanisms []string            `json:"complexity_mechanisms,omitempty"`
	CacheHitTypes        []string            `json:"cache_hit_types,omitempty"`
	Stream               *bool               `json:"stream,omitempty"`
	MissingCostOnly      bool                `json:"missing_cost_only,omitempty"`
	MinLatency           *float64            `json:"min_latency,omitempty"`
	MaxLatency           *float64            `json:"max_latency,omitempty"`
	MinTokens            *int                `json:"min_tokens,omitempty"`
	MaxTokens            *int                `json:"max_tokens,omitempty"`
	MinCost              *float64            `json:"min_cost,omitempty"`
	MaxCost              *float64            `json:"max_cost,omitempty"`
	MetadataFilters      map[string][]string `json:"metadata_filters,omitempty"`
	StartTime            *time.Time          `json:"start_time,omitempty"`
	EndTime              *time.Time          `json:"end_time,omitempty"`
}

// ProxyLogSearchResult is one page of a proxy_logs search.
type ProxyLogSearchResult struct {
	Logs       []*ProxyLog       `json:"logs"`
	Pagination PaginationOptions `json:"pagination"`
	Stats      *ProxyLogStats    `json:"stats,omitempty"`
	HasLogs    bool              `json:"has_logs"`
}

// ProxyLogStats aggregates metrics over matching proxy_logs rows.
type ProxyLogStats struct {
	TotalRequests    int64   `json:"total_requests"`
	SuccessCount     int64   `json:"success_count"`
	BlockedCount     int64   `json:"blocked_count"`
	ErrorCount       int64   `json:"error_count"`
	RoutedCount      int64   `json:"routed_count"`
	PassthroughCount int64   `json:"passthrough_count"`
	TunneledCount    int64   `json:"tunneled_count"`
	AverageLatency   float64 `json:"average_latency"`
	TotalBytes       int64   `json:"total_bytes"`
	TotalTokens      int64   `json:"total_tokens"`
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	TotalCost        float64 `json:"total_cost"`
}

// ProxyLogFilterRuleOption is an id/name pair for filter dropdowns.
type ProxyLogFilterRuleOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ProxyLogFilterData lists distinct values observed in proxy_logs for filter controls.
type ProxyLogFilterData struct {
	TargetDomains  []string                   `json:"target_domains,omitempty"`
	HTTPMethods    []string                   `json:"http_methods,omitempty"`
	EntryChannels  []string                   `json:"entry_channels,omitempty"`
	Dispositions   []string                   `json:"dispositions,omitempty"`
	BlockRules     []ProxyLogFilterRuleOption `json:"block_rules,omitempty"`
	MatchedRules   []ProxyLogFilterRuleOption `json:"matched_rules,omitempty"`
	Providers      []string                   `json:"providers,omitempty"`
	Models         []string                   `json:"models,omitempty"`
	Aliases        []string                   `json:"aliases,omitempty"`
	SelectedKeys   []ProxyLogFilterRuleOption `json:"selected_keys,omitempty"`
	VirtualKeys    []ProxyLogFilterRuleOption `json:"virtual_keys,omitempty"`
	RoutingRules   []ProxyLogFilterRuleOption `json:"routing_rules,omitempty"`
	RoutingEngines []string                   `json:"routing_engines,omitempty"`
	StopReasons    []string                   `json:"stop_reasons,omitempty"`
	ToolCallNames  []string                   `json:"tool_call_names,omitempty"`
	Apps           []string                   `json:"apps,omitempty"`
	UserAgents     []string                   `json:"user_agents,omitempty"`
	MetadataKeys   map[string][]string        `json:"metadata_keys,omitempty"`
}

// ProxyLogTraceResult holds the full fallback attempt chain and normalized request trace for a proxy log.
type ProxyLogTraceResult struct {
	Root     *ProxyLog     `json:"root,omitempty"`
	Attempts []*ProxyLog   `json:"attempts,omitempty"`
	Trace    *RequestTrace `json:"trace,omitempty"`
}

func (s *RDBLogStore) applyProxyLogFilters(query *gorm.DB, f ProxyLogFilters) *gorm.DB {
	dialect := query.Dialector.Name()
	if f.RequestID != "" {
		return query.Where("id = ?", f.RequestID)
	}
	if f.ProxyScope != "" {
		query = query.Where("proxy_scope = ?", f.ProxyScope)
	}
	if f.ParentRequestID != "" {
		query = query.Where("parent_request_id = ?", f.ParentRequestID)
	} else if f.RootsOnly {
		query = query.Where("(parent_request_id IS NULL OR parent_request_id = '')")
	}
	if len(f.Status) > 0 {
		query = query.Where("status IN ?", f.Status)
	}
	if len(f.Dispositions) > 0 {
		query = query.Where("disposition IN ?", f.Dispositions)
	}
	if len(f.EntryChannels) > 0 {
		query = query.Where("entry_channel IN ?", f.EntryChannels)
	}
	if len(f.TargetDomains) > 0 {
		query = query.Where("target_domain IN ?", f.TargetDomains)
	}
	if len(f.HTTPMethods) > 0 {
		query = query.Where("http_method IN ?", f.HTTPMethods)
	}
	if f.EndpointPath != "" {
		query = query.Where("LOWER(endpoint_path) LIKE ?", "%"+strings.ToLower(f.EndpointPath)+"%")
	}
	if len(f.BlockRuleIDs) > 0 {
		query = query.Where("block_rule_id IN ?", f.BlockRuleIDs)
	}
	if len(f.MatchedRuleIDs) > 0 {
		query = query.Where("matched_rule_id IN ?", f.MatchedRuleIDs)
	}
	if len(f.Providers) > 0 {
		query = query.Where("provider IN ?", f.Providers)
	}
	if len(f.Models) > 0 {
		query = query.Where("model IN ?", f.Models)
	}
	if len(f.Aliases) > 0 {
		query = query.Where("alias IN ?", f.Aliases)
	}
	if len(f.Objects) > 0 {
		query = query.Where("object_type IN ?", f.Objects)
	}
	if len(f.SelectedKeyIDs) > 0 {
		query = query.Where("selected_key_id IN ?", f.SelectedKeyIDs)
	}
	if len(f.VirtualKeyIDs) > 0 {
		query = query.Where("virtual_key_id IN ?", f.VirtualKeyIDs)
	}
	if len(f.RoutingRuleIDs) > 0 {
		query = query.Where("routing_rule_id IN ?", f.RoutingRuleIDs)
	}
	if len(f.ModelRouterIDs) > 0 {
		query = query.Where("model_router_id IN ?", f.ModelRouterIDs)
	}
	if len(f.RoutingEngineUsed) > 0 {
		conds := make([]string, 0, len(f.RoutingEngineUsed))
		args := make([]any, 0, len(f.RoutingEngineUsed))
		for _, eng := range f.RoutingEngineUsed {
			conds = append(conds, "routing_engines_used LIKE ?")
			args = append(args, "%"+eng+"%")
		}
		query = query.Where("("+strings.Join(conds, " OR ")+")", args...)
	}
	if len(f.Apps) > 0 {
		query = query.Where("app IN ?", f.Apps)
	}
	if len(f.UserAgents) > 0 {
		query = query.Where("user_agent IN ?", f.UserAgents)
	}
	if len(f.StopReasons) > 0 {
		query = query.Where("stop_reason IN ?", f.StopReasons)
	}
	if len(f.ToolCallNames) > 0 {
		conds := make([]string, 0, len(f.ToolCallNames))
		args := make([]any, 0, len(f.ToolCallNames))
		for _, name := range f.ToolCallNames {
			conds = append(conds, "(',' || COALESCE(tool_call_names, '') || ',') LIKE ?")
			if dialect == "mysql" || dialect == "clickhouse" {
				conds[len(conds)-1] = "CONCAT(',', COALESCE(tool_call_names, ''), ',') LIKE ?"
			}
			args = append(args, "%,"+name+",%")
		}
		query = query.Where("("+strings.Join(conds, " OR ")+")", args...)
	}
	if len(f.ComplexityTiers) > 0 {
		query = query.Where("complexity_tier IN ?", f.ComplexityTiers)
	}
	if len(f.ComplexityMechanisms) > 0 {
		query = query.Where("complexity_mechanism IN ?", f.ComplexityMechanisms)
	}
	if len(f.CacheHitTypes) > 0 {
		conds := make([]string, 0, len(f.CacheHitTypes))
		args := make([]any, 0, len(f.CacheHitTypes))
		for _, hitType := range f.CacheHitTypes {
			conds = append(conds, "cache_debug LIKE ?")
			args = append(args, fmt.Sprintf(`%%"hit_type":%q%%`, hitType))
		}
		query = query.Where("("+strings.Join(conds, " OR ")+")", args...)
	}
	if f.Stream != nil {
		query = query.Where("stream = ?", *f.Stream)
	}
	if f.MissingCostOnly {
		query = query.Where("(cost IS NULL OR cost = 0)")
	}
	if f.MinLatency != nil {
		query = query.Where("latency >= ?", *f.MinLatency)
	}
	if f.MaxLatency != nil {
		query = query.Where("latency <= ?", *f.MaxLatency)
	}
	if f.MinTokens != nil {
		query = query.Where("total_tokens >= ?", *f.MinTokens)
	}
	if f.MaxTokens != nil {
		query = query.Where("total_tokens <= ?", *f.MaxTokens)
	}
	if f.MinCost != nil {
		query = query.Where("cost >= ?", *f.MinCost)
	}
	if f.MaxCost != nil {
		query = query.Where("cost <= ?", *f.MaxCost)
	}
	if f.ContentSearch != "" {
		like := "%" + strings.ToLower(f.ContentSearch) + "%"
		query = query.Where(
			"(LOWER(COALESCE(content_summary, '')) LIKE ? OR LOWER(COALESCE(input_history, '')) LIKE ? OR LOWER(COALESCE(responses_input_history, '')) LIKE ? OR LOWER(COALESCE(output_message, '')) LIKE ? OR LOWER(COALESCE(responses_output, '')) LIKE ? OR LOWER(COALESCE(request_body, '')) LIKE ? OR LOWER(COALESCE(response_body, '')) LIKE ? OR LOWER(COALESCE(target_domain, '')) LIKE ? OR LOWER(COALESCE(endpoint_path, '')) LIKE ? OR LOWER(COALESCE(model, '')) LIKE ? OR LOWER(COALESCE(error_message, '')) LIKE ?)",
			like, like, like, like, like, like, like, like, like, like, like,
		)
	}
	if f.Search != "" {
		like := "%" + strings.ToLower(f.Search) + "%"
		query = query.Where(
			"(LOWER(id) LIKE ? OR LOWER(target_domain) LIKE ? OR LOWER(endpoint_path) LIKE ? OR LOWER(model) LIKE ? OR LOWER(provider) LIKE ? OR LOWER(COALESCE(error_message, '')) LIKE ? OR LOWER(COALESCE(content_summary, '')) LIKE ?)",
			like, like, like, like, like, like, like,
		)
	}
	if len(f.MetadataFilters) > 0 {
		var metadataConds []string
		var metadataArgs [][]any
		for key, values := range f.MetadataFilters {
			if !isValidMetadataKey(key) || len(values) == 0 {
				continue
			}
			if len(values) > MaxMetadataFilterValuesPerKey {
				values = values[:MaxMetadataFilterValuesPerKey]
			}
			conds := make([]string, 0, len(values))
			args := make([]any, 0, len(values)*4)
			for _, value := range values {
				cond, condArgs := metadataValueCondition(dialect, key, value)
				conds = append(conds, cond)
				args = append(args, condArgs...)
			}
			metadataConds = append(metadataConds, "("+strings.Join(conds, " OR ")+")")
			metadataArgs = append(metadataArgs, args)
		}
		if len(metadataConds) > 0 {
			switch dialect {
			case "postgres":
				query = query.Where("metadata IS NOT NULL AND metadata IS JSON OBJECT")
			case "clickhouse":
				query = query.Where("metadata IS NOT NULL AND isValidJSON(metadata)")
			default:
				query = query.Where("metadata IS NOT NULL AND json_valid(metadata) AND json_type(metadata) = 'object'")
			}
			for i, cond := range metadataConds {
				query = query.Where(cond, metadataArgs[i]...)
			}
		}
	}
	if f.StartTime != nil {
		ph, arg := timestampBound(dialect, *f.StartTime, lowerTimeBound)
		query = query.Where("timestamp >= "+ph, arg)
	}
	if f.EndTime != nil {
		ph, arg := timestampBound(dialect, *f.EndTime, upperTimeBound)
		query = query.Where("timestamp <= "+ph, arg)
	}
	return query
}

// BatchCreateProxyLogsIfNotExists inserts proxy_logs rows whose id is absent and returns inserted IDs.
func (s *RDBLogStore) BatchCreateProxyLogsIfNotExists(ctx context.Context, entries []*ProxyLog) ([]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(entries))
	unique := make([]*ProxyLog, 0, len(entries))
	candidateIDs := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry == nil || entry.ID == "" {
			continue
		}
		if _, ok := seen[entry.ID]; ok {
			continue
		}
		seen[entry.ID] = struct{}{}
		unique = append(unique, entry)
		candidateIDs = append(candidateIDs, entry.ID)
	}
	if len(unique) == 0 {
		return nil, nil
	}
	var existingIDs []string
	if err := s.db.WithContext(ctx).Model(&ProxyLog{}).Where("id IN ?", candidateIDs).Pluck("id", &existingIDs).Error; err != nil {
		return nil, err
	}
	existingSet := make(map[string]struct{}, len(existingIDs))
	for _, id := range existingIDs {
		existingSet[id] = struct{}{}
	}
	missing := make([]*ProxyLog, 0, len(unique))
	for _, entry := range unique {
		if _, exists := existingSet[entry.ID]; !exists {
			missing = append(missing, entry)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(&missing).Error; err != nil {
			return err
		}
		return s.upsertStatRecordsForProxyLogs(tx, missing)
	})
	if err != nil {
		return nil, err
	}
	inserted := make([]string, 0, len(missing))
	for _, entry := range missing {
		inserted = append(inserted, entry.ID)
	}
	return inserted, nil
}

// FindProxyLog loads one ProxyLog row by ID, returning ErrNotFound when absent.
func (s *RDBLogStore) FindProxyLog(ctx context.Context, id string) (*ProxyLog, error) {
	var entry ProxyLog
	err := s.ScopedDB(ctx).Where("id = ?", id).First(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// proxyLogListSelectColumns returns the lightweight metadata projection for list
// and billing queries. Large payload columns (request/response bodies, raw payloads,
// headers, histories, tools, params, tool_calls, plugin_logs, error_details) are
// omitted so SearchProxyLogs avoids reading and JSON-unmarshaling them per row;
// FindProxyLog (GET /api/proxy/logs/{id}) still loads the full row on demand.
func proxyLogListSelectColumns() string {
	return strings.Join([]string{
		"id", "timestamp", "created_at", "proxy_scope", "entry_channel",
		"http_method", "target_domain", "endpoint_path", "raw_query",
		"disposition", "status", "status_code", "stream", "latency",
		"bytes_in", "bytes_out", "provider", "model",
		"matched_rule_id", "matched_rule_name",
		"block_rule_id", "block_rule_name", "block_action",
		"linked_log_id", "user_agent", "client_ip",
		"virtual_key_id", "virtual_key_name",
		"error_message", "content_hidden",
		"object_type", "is_passthrough", "alias", "served_model",
		"parent_request_id", "fallback_index", "number_of_retries",
		"selected_key_id", "selected_key_name",
		"routing_rule_id", "routing_rule_name",
		"model_router_id", "model_router_name", "routing_engines_used",
		"complexity_tier", "complexity_mechanism",
		"app", "session_id", "agent_correlation_id",
		"tool_call_names", "stop_reason",
		"token_usage", "prompt_tokens", "completion_tokens", "total_tokens", "cached_read_tokens",
		"cost", "input_cost", "output_cost", "additional_cost",
		"upstream_latency", "overhead_latency",
		"cache_debug", "guardrail_debug", "routing_metadata", "metadata",
		fmt.Sprintf("substr(content_summary, 1, %d) AS content_summary", MaxContentSummaryBytes),
		"is_large_payload_request", "is_large_payload_response", "has_object",
	}, ", ")
}

// SearchProxyLogs returns a paginated page of proxy_logs matching the filters.
func (s *RDBLogStore) SearchProxyLogs(ctx context.Context, filters ProxyLogFilters, pagination PaginationOptions) (*ProxyLogSearchResult, error) {
	orderCol := "timestamp"
	switch pagination.SortBy {
	case "latency":
		orderCol = "latency"
	case "tokens":
		orderCol = "total_tokens"
	case "cost":
		orderCol = "cost"
	}
	orderDir := "DESC"
	if strings.EqualFold(pagination.Order, "asc") {
		orderDir = "ASC"
	}

	limit := pagination.Limit
	if limit <= 0 {
		limit = 25
	}
	offset := max(pagination.Offset, 0)

	// Run COUNT and lightweight list fetch concurrently (matching RDBLogStore.searchLogs).
	// Each goroutine constructs its own *gorm.DB because Count() mutates the session.
	var totalCount int64
	var logs []*ProxyLog
	g, gCtx := errgroup.WithContext(ctx)

	if !pagination.SkipCount {
		g.Go(func() error {
			countQuery := s.applyProxyLogFilters(s.ScopedDB(gCtx).Model(&ProxyLog{}), filters)
			return countQuery.Count(&totalCount).Error
		})
	}

	g.Go(func() error {
		dataQuery := s.applyProxyLogFilters(s.ScopedDB(gCtx).Model(&ProxyLog{}), filters)
		if pagination.AfterTimestamp != nil && pagination.AfterID != "" {
			dialect := dataQuery.Dialector.Name()
			ph, arg := timestampBound(dialect, *pagination.AfterTimestamp, cursorTimeBound)
			dataQuery = dataQuery.Where(fmt.Sprintf("(timestamp > %s OR (timestamp = %s AND id > ?))", ph, ph), arg, arg, pagination.AfterID)
		}
		return dataQuery.Select(proxyLogListSelectColumns()).
			Order(fmt.Sprintf("%s %s, id %s", orderCol, orderDir, orderDir)).
			Limit(limit).
			Offset(offset).
			Find(&logs).Error
	})

	if err := g.Wait(); err != nil {
		return nil, err
	}
	pagination.TotalCount = totalCount

	if filters.RootsOnly && len(logs) > 0 {
		rootIDs := make([]string, 0, len(logs))
		byID := make(map[string]*ProxyLog, len(logs))
		for _, row := range logs {
			if row != nil && row.ID != "" {
				rootIDs = append(rootIDs, row.ID)
				byID[row.ID] = row
			}
		}
		if len(rootIDs) > 0 {
			type childAgg struct {
				ParentID string  `gorm:"column:parent_request_id"`
				Cnt      int     `gorm:"column:cnt"`
				CostSum  float64 `gorm:"column:cost_sum"`
				TokSum   int     `gorm:"column:tok_sum"`
			}
			var aggs []childAgg
			if err := s.ScopedDB(ctx).Model(&ProxyLog{}).
				Select("parent_request_id, COUNT(*) AS cnt, COALESCE(SUM(cost), 0) AS cost_sum, COALESCE(SUM(total_tokens), 0) AS tok_sum").
				Where("parent_request_id IN ?", rootIDs).
				Group("parent_request_id").
				Scan(&aggs).Error; err == nil {
				for _, a := range aggs {
					if r, ok := byID[a.ParentID]; ok {
						r.ChildCount = a.Cnt
						r.ChildrenCost = a.CostSum
						r.ChildrenTokens = a.TokSum
					}
				}
			}
		}
	}

	hasLogs := len(logs) > 0
	if !hasLogs {
		var probe []string
		if err := s.ScopedDB(ctx).Model(&ProxyLog{}).Limit(1).Pluck("id", &probe).Error; err == nil {
			hasLogs = len(probe) > 0
		}
	}

	return &ProxyLogSearchResult{
		Logs:       logs,
		Pagination: pagination,
		HasLogs:    hasLogs,
	}, nil
}

// GetProxyLogStats aggregates summary counts, average latency, bytes, tokens, and cost for matching proxy_logs.
func (s *RDBLogStore) GetProxyLogStats(ctx context.Context, filters ProxyLogFilters) (*ProxyLogStats, error) {
	query := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters)
	var row struct {
		TotalRequests    int64           `gorm:"column:total_requests"`
		SuccessCount     int64           `gorm:"column:success_count"`
		BlockedCount     int64           `gorm:"column:blocked_count"`
		ErrorCount       int64           `gorm:"column:error_count"`
		RoutedCount      int64           `gorm:"column:routed_count"`
		PassthroughCount int64           `gorm:"column:passthrough_count"`
		TunneledCount    int64           `gorm:"column:tunneled_count"`
		AverageLatency   sql.NullFloat64 `gorm:"column:average_latency"`
		TotalBytes       sql.NullInt64   `gorm:"column:total_bytes"`
		TotalTokens      sql.NullInt64   `gorm:"column:total_tokens"`
		PromptTokens     sql.NullInt64   `gorm:"column:prompt_tokens"`
		CompletionTokens sql.NullInt64   `gorm:"column:completion_tokens"`
		TotalCost        sql.NullFloat64 `gorm:"column:total_cost"`
	}
	if err := query.Select(
		"COUNT(*) AS total_requests, " +
			"SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END) AS success_count, " +
			"SUM(CASE WHEN disposition = 'blocked' OR status = 'blocked' THEN 1 ELSE 0 END) AS blocked_count, " +
			"SUM(CASE WHEN status = 'error' THEN 1 ELSE 0 END) AS error_count, " +
			"SUM(CASE WHEN disposition = 'routed' THEN 1 ELSE 0 END) AS routed_count, " +
			"SUM(CASE WHEN disposition = 'passthrough' THEN 1 ELSE 0 END) AS passthrough_count, " +
			"SUM(CASE WHEN disposition = 'tunneled' THEN 1 ELSE 0 END) AS tunneled_count, " +
			"AVG(latency) AS average_latency, " +
			"COALESCE(SUM(bytes_in + bytes_out), 0) AS total_bytes, " +
			"COALESCE(SUM(total_tokens), 0) AS total_tokens, " +
			"COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens, " +
			"COALESCE(SUM(completion_tokens), 0) AS completion_tokens, " +
			"COALESCE(SUM(cost), 0) AS total_cost",
	).Scan(&row).Error; err != nil {
		return nil, err
	}
	return &ProxyLogStats{
		TotalRequests:    row.TotalRequests,
		SuccessCount:     row.SuccessCount,
		BlockedCount:     row.BlockedCount,
		ErrorCount:       row.ErrorCount,
		RoutedCount:      row.RoutedCount,
		PassthroughCount: row.PassthroughCount,
		TunneledCount:    row.TunneledCount,
		AverageLatency:   row.AverageLatency.Float64,
		TotalBytes:       row.TotalBytes.Int64,
		TotalTokens:      row.TotalTokens.Int64,
		PromptTokens:     row.PromptTokens.Int64,
		CompletionTokens: row.CompletionTokens.Int64,
		TotalCost:        row.TotalCost.Float64,
	}, nil
}

// GetProxyLogFilterData returns distinct filter values from recent proxy_logs.
// dimensions limits the work to the named JSON fields (e.g. "models"); empty loads all of them.
func (s *RDBLogStore) GetProxyLogFilterData(ctx context.Context, dimensions []string, limit int, query string) (*ProxyLogFilterData, error) {
	if limit <= 0 || limit > defaultMaxSearchLimit {
		limit = defaultMaxSearchLimit
	}
	query = strings.TrimSpace(query)
	cutoff := time.Now().UTC().AddDate(0, 0, -defaultFilterDataCutoffDays)

	distinctStrings := func(dimCtx context.Context, col string) ([]string, error) {
		var values []string
		q := s.ScopedDB(dimCtx).Model(&ProxyLog{}).Distinct().
			Where(col+" IS NOT NULL AND "+col+" <> '' AND timestamp >= ?", cutoff)
		if query != "" {
			q = s.applyLikeFilter(q, col, query)
		}
		if err := q.Order(col+" ASC").Limit(limit).Pluck(col, &values).Error; err != nil {
			return nil, err
		}
		if values == nil {
			values = []string{}
		}
		return values, nil
	}

	distinctCSV := func(dimCtx context.Context, col string) ([]string, error) {
		var raw []string
		q := s.ScopedDB(dimCtx).Model(&ProxyLog{}).Distinct().
			Where(col+" IS NOT NULL AND "+col+" <> '' AND timestamp >= ?", cutoff)
		if query != "" {
			q = s.applyLikeFilter(q, col, query)
		}
		if err := q.Limit(limit).Pluck(col, &raw).Error; err != nil {
			return nil, err
		}
		return splitCommaListValues(raw, query, limit), nil
	}

	distinctRuleOptions := func(dimCtx context.Context, idCol, nameCol string) ([]ProxyLogFilterRuleOption, error) {
		var rows []struct {
			ID   string `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		nameExpr := fmt.Sprintf("COALESCE(NULLIF(%s, ''), %s)", nameCol, idCol)
		q := s.ScopedDB(dimCtx).Model(&ProxyLog{}).
			Select(fmt.Sprintf("DISTINCT %s AS id, %s AS name", idCol, nameExpr)).
			Where(idCol+" IS NOT NULL AND "+idCol+" <> '' AND timestamp >= ?", cutoff)
		if query != "" {
			q = s.applyLikeFilter(q, nameExpr, query)
		}
		if err := q.Order("name ASC").
			Limit(limit).
			Scan(&rows).Error; err != nil {
			return nil, err
		}
		out := make([]ProxyLogFilterRuleOption, 0, len(rows))
		for _, r := range rows {
			out = append(out, ProxyLogFilterRuleOption{ID: r.ID, Name: r.Name})
		}
		return out, nil
	}

	out := &ProxyLogFilterData{}
	strings1 := func(dst *[]string, col string) func(context.Context) error {
		return func(dimCtx context.Context) (err error) { *dst, err = distinctStrings(dimCtx, col); return err }
	}
	csv1 := func(dst *[]string, col string) func(context.Context) error {
		return func(dimCtx context.Context) (err error) { *dst, err = distinctCSV(dimCtx, col); return err }
	}
	options1 := func(dst *[]ProxyLogFilterRuleOption, idCol, nameCol string) func(context.Context) error {
		return func(dimCtx context.Context) (err error) {
			*dst, err = distinctRuleOptions(dimCtx, idCol, nameCol)
			return err
		}
	}
	// Keyed by the JSON field name so the UI can request a single dimension.
	loaders := []struct {
		dimension string
		load      func(context.Context) error
	}{
		{"target_domains", strings1(&out.TargetDomains, "target_domain")},
		{"http_methods", strings1(&out.HTTPMethods, "http_method")},
		{"entry_channels", strings1(&out.EntryChannels, "entry_channel")},
		{"dispositions", strings1(&out.Dispositions, "disposition")},
		{"block_rules", options1(&out.BlockRules, "block_rule_id", "block_rule_name")},
		{"matched_rules", options1(&out.MatchedRules, "matched_rule_id", "matched_rule_name")},
		{"providers", strings1(&out.Providers, "provider")},
		{"models", strings1(&out.Models, "model")},
		{"aliases", strings1(&out.Aliases, "alias")},
		{"selected_keys", options1(&out.SelectedKeys, "selected_key_id", "selected_key_name")},
		{"virtual_keys", options1(&out.VirtualKeys, "virtual_key_id", "virtual_key_name")},
		{"routing_rules", options1(&out.RoutingRules, "routing_rule_id", "routing_rule_name")},
		{"routing_engines", csv1(&out.RoutingEngines, "routing_engines_used")},
		{"stop_reasons", strings1(&out.StopReasons, "stop_reason")},
		{"tool_call_names", csv1(&out.ToolCallNames, "tool_call_names")},
		{"apps", strings1(&out.Apps, "app")},
		{"user_agents", strings1(&out.UserAgents, "user_agent")},
		{"metadata_keys", func(dimCtx context.Context) error {
			var metaJSONRows []string
			if err := s.ScopedDB(dimCtx).Model(&ProxyLog{}).
				Where("metadata IS NOT NULL AND metadata <> '' AND metadata <> '{}' AND timestamp >= ?", cutoff).
				Order("timestamp DESC").Limit(maxMetadataRows).Pluck("metadata", &metaJSONRows).Error; err != nil {
				return err
			}
			out.MetadataKeys = extractMetadataKeysFromJSONRows(metaJSONRows, query, maxMetadataValuesPerKey)
			return nil
		}},
	}

	requested := make(map[string]struct{}, len(dimensions))
	for _, d := range dimensions {
		requested[d] = struct{}{}
	}
	g, dimCtx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for _, l := range loaders {
		// No dimensions requested means "all", which keeps the original behaviour.
		if _, ok := requested[l.dimension]; len(requested) > 0 && !ok {
			continue
		}
		loader := l.load
		g.Go(func() error {
			return loader(dimCtx)
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetProxyLogsHistogram returns time-bucketed request volume and status counts for proxy_logs.
func (s *RDBLogStore) GetProxyLogsHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*HistogramResult, error) {
	if bucketSizeSeconds <= 0 {
		bucketSizeSeconds = DefaultBucketSize(filters.StartTime, filters.EndTime)
	}
	dialect := s.db.Dialector.Name()
	bucketExpr := unixBucketExpr(dialect, bucketSizeSeconds)

	var rows []struct {
		BucketTimestamp int64 `gorm:"column:bucket_timestamp"`
		Count           int64 `gorm:"column:count"`
		Success         int64 `gorm:"column:success"`
		Error           int64 `gorm:"column:error"`
		Cancelled       int64 `gorm:"column:cancelled"`
	}
	q := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters)
	if err := q.Select(fmt.Sprintf(
		"%s AS bucket_timestamp, COUNT(*) AS count, "+
			"SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END) AS success, "+
			"SUM(CASE WHEN status IN ('error','blocked') THEN 1 ELSE 0 END) AS error, "+
			"SUM(CASE WHEN status = 'cancelled' THEN 1 ELSE 0 END) AS cancelled",
		bucketExpr,
	)).Group("bucket_timestamp").Order("bucket_timestamp ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}

	byTS := make(map[int64]HistogramBucket, len(rows))
	for _, r := range rows {
		byTS[r.BucketTimestamp] = HistogramBucket{
			Timestamp: time.Unix(r.BucketTimestamp, 0).UTC(),
			Count:     r.Count,
			Success:   r.Success,
			Error:     r.Error,
			Cancelled: r.Cancelled,
		}
	}

	timestamps := generateBucketTimestamps(filters.StartTime, filters.EndTime, bucketSizeSeconds)
	buckets := make([]HistogramBucket, 0, max(len(timestamps), len(rows)))
	if len(timestamps) > 0 {
		for _, ts := range timestamps {
			if b, ok := byTS[ts]; ok {
				buckets = append(buckets, b)
			} else {
				buckets = append(buckets, HistogramBucket{Timestamp: time.Unix(ts, 0).UTC()})
			}
		}
	} else {
		for _, r := range rows {
			buckets = append(buckets, byTS[r.BucketTimestamp])
		}
	}

	return &HistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds}, nil
}

// GetProxyLogsTokenHistogram returns time-bucketed token usage for proxy_logs.
func (s *RDBLogStore) GetProxyLogsTokenHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*TokenHistogramResult, error) {
	if bucketSizeSeconds <= 0 {
		bucketSizeSeconds = DefaultBucketSize(filters.StartTime, filters.EndTime)
	}
	dialect := s.db.Dialector.Name()
	bucketExpr := unixBucketExpr(dialect, bucketSizeSeconds)

	var rows []struct {
		BucketTimestamp  int64 `gorm:"column:bucket_timestamp"`
		PromptTokens     int64 `gorm:"column:prompt_tokens"`
		CompletionTokens int64 `gorm:"column:completion_tokens"`
		TotalTokens      int64 `gorm:"column:total_tokens"`
		CachedReadTokens int64 `gorm:"column:cached_read_tokens"`
	}
	q := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters)
	if err := q.Select(fmt.Sprintf(
		"%s AS bucket_timestamp, COALESCE(SUM(prompt_tokens), 0) AS prompt_tokens, COALESCE(SUM(completion_tokens), 0) AS completion_tokens, COALESCE(SUM(total_tokens), 0) AS total_tokens, COALESCE(SUM(cached_read_tokens), 0) AS cached_read_tokens",
		bucketExpr,
	)).Group("bucket_timestamp").Order("bucket_timestamp ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}

	byTS := make(map[int64]TokenHistogramBucket, len(rows))
	for _, r := range rows {
		byTS[r.BucketTimestamp] = TokenHistogramBucket{
			Timestamp:        time.Unix(r.BucketTimestamp, 0).UTC(),
			PromptTokens:     r.PromptTokens,
			CompletionTokens: r.CompletionTokens,
			TotalTokens:      r.TotalTokens,
			CachedReadTokens: r.CachedReadTokens,
		}
	}

	timestamps := generateBucketTimestamps(filters.StartTime, filters.EndTime, bucketSizeSeconds)
	buckets := make([]TokenHistogramBucket, 0, max(len(timestamps), len(rows)))
	if len(timestamps) > 0 {
		for _, ts := range timestamps {
			if b, ok := byTS[ts]; ok {
				buckets = append(buckets, b)
			} else {
				buckets = append(buckets, TokenHistogramBucket{Timestamp: time.Unix(ts, 0).UTC()})
			}
		}
	} else {
		for _, r := range rows {
			buckets = append(buckets, byTS[r.BucketTimestamp])
		}
	}
	return &TokenHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds}, nil
}

// GetProxyLogsCostHistogram returns time-bucketed cost and model breakdown for proxy_logs.
func (s *RDBLogStore) GetProxyLogsCostHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*CostHistogramResult, error) {
	if bucketSizeSeconds <= 0 {
		bucketSizeSeconds = DefaultBucketSize(filters.StartTime, filters.EndTime)
	}
	dialect := s.db.Dialector.Name()
	bucketExpr := unixBucketExpr(dialect, bucketSizeSeconds)

	var rows []struct {
		BucketTimestamp int64   `gorm:"column:bucket_timestamp"`
		Model           string  `gorm:"column:model"`
		CostSum         float64 `gorm:"column:cost_sum"`
	}
	q := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters)
	if err := q.Select(fmt.Sprintf(
		"%s AS bucket_timestamp, COALESCE(model, '') AS model, COALESCE(SUM(cost), 0) AS cost_sum",
		bucketExpr,
	)).Group("bucket_timestamp, COALESCE(model, '')").Order("bucket_timestamp ASC").Scan(&rows).Error; err != nil {
		return nil, err
	}

	bucketMap := make(map[int64]*CostHistogramBucket)
	modelSet := make(map[string]struct{})
	for _, r := range rows {
		b := bucketMap[r.BucketTimestamp]
		if b == nil {
			b = &CostHistogramBucket{
				Timestamp: time.Unix(r.BucketTimestamp, 0).UTC(),
				ByModel:   make(map[string]float64),
			}
			bucketMap[r.BucketTimestamp] = b
		}
		b.TotalCost += r.CostSum
		if r.Model != "" {
			b.ByModel[r.Model] += r.CostSum
			modelSet[r.Model] = struct{}{}
		}
	}

	models := make([]string, 0, len(modelSet))
	for m := range modelSet {
		models = append(models, m)
	}
	sort.Strings(models)

	timestamps := generateBucketTimestamps(filters.StartTime, filters.EndTime, bucketSizeSeconds)
	buckets := make([]CostHistogramBucket, 0, max(len(timestamps), len(bucketMap)))
	if len(timestamps) > 0 {
		for _, ts := range timestamps {
			if b := bucketMap[ts]; b != nil {
				buckets = append(buckets, *b)
			} else {
				buckets = append(buckets, CostHistogramBucket{Timestamp: time.Unix(ts, 0).UTC(), ByModel: map[string]float64{}})
			}
		}
	} else {
		var keys []int64
		for k := range bucketMap {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		for _, k := range keys {
			buckets = append(buckets, *bucketMap[k])
		}
	}
	return &CostHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds, Models: models}, nil
}

// GetProxyLogsLatencyHistogram returns time-bucketed latency & overhead percentiles for proxy_logs.
func (s *RDBLogStore) GetProxyLogsLatencyHistogram(ctx context.Context, filters ProxyLogFilters, bucketSizeSeconds int64) (*LatencyHistogramResult, error) {
	if bucketSizeSeconds <= 0 {
		bucketSizeSeconds = DefaultBucketSize(filters.StartTime, filters.EndTime)
	}
	dialect := s.db.Dialector.Name()
	bucketExpr := unixBucketExpr(dialect, bucketSizeSeconds)

	var raw []struct {
		BucketTimestamp int64           `gorm:"column:bucket_timestamp"`
		Latency         sql.NullFloat64 `gorm:"column:latency"`
		OverheadLatency sql.NullFloat64 `gorm:"column:overhead_latency"`
	}
	q := s.applyProxyLogFilters(s.ScopedDB(ctx).Model(&ProxyLog{}), filters).Where("latency IS NOT NULL")
	if err := q.Select(fmt.Sprintf("%s AS bucket_timestamp, latency, overhead_latency", bucketExpr)).
		Order("bucket_timestamp ASC").Scan(&raw).Error; err != nil {
		return nil, err
	}

	type bucketSamples struct {
		latencies []float64
		overheads []float64
	}
	grouped := make(map[int64]*bucketSamples)
	for _, r := range raw {
		g := grouped[r.BucketTimestamp]
		if g == nil {
			g = &bucketSamples{}
			grouped[r.BucketTimestamp] = g
		}
		if r.Latency.Valid {
			g.latencies = append(g.latencies, r.Latency.Float64)
		}
		if r.OverheadLatency.Valid {
			g.overheads = append(g.overheads, r.OverheadLatency.Float64)
		}
	}

	buildBucket := func(ts int64) LatencyHistogramBucket {
		g := grouped[ts]
		b := LatencyHistogramBucket{Timestamp: time.Unix(ts, 0).UTC()}
		if g == nil || len(g.latencies) == 0 {
			return b
		}
		sort.Float64s(g.latencies)
		var sum float64
		for _, v := range g.latencies {
			sum += v
		}
		b.TotalRequests = int64(len(g.latencies))
		b.AvgLatency = sum / float64(len(g.latencies))
		b.P90Latency = computePercentile(g.latencies, 0.90)
		b.P95Latency = computePercentile(g.latencies, 0.95)
		b.P99Latency = computePercentile(g.latencies, 0.99)
		if len(g.overheads) > 0 {
			sort.Float64s(g.overheads)
			var ohSum float64
			for _, v := range g.overheads {
				ohSum += v
			}
			b.AvgOverhead = ohSum / float64(len(g.overheads))
			b.P90Overhead = computePercentile(g.overheads, 0.90)
			b.P95Overhead = computePercentile(g.overheads, 0.95)
			b.P99Overhead = computePercentile(g.overheads, 0.99)
		}
		return b
	}

	timestamps := generateBucketTimestamps(filters.StartTime, filters.EndTime, bucketSizeSeconds)
	buckets := make([]LatencyHistogramBucket, 0, max(len(timestamps), len(grouped)))
	if len(timestamps) > 0 {
		for _, ts := range timestamps {
			buckets = append(buckets, buildBucket(ts))
		}
	} else {
		var keys []int64
		for k := range grouped {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		for _, k := range keys {
			buckets = append(buckets, buildBucket(k))
		}
	}
	return &LatencyHistogramResult{Buckets: buckets, BucketSizeSeconds: bucketSizeSeconds}, nil
}

// GetProxyLogTrace resolves the full fallback attempt chain and normalized request trace for a proxy log ID.
func (s *RDBLogStore) GetProxyLogTrace(ctx context.Context, id string) (*ProxyLogTraceResult, error) {
	target, err := s.FindProxyLog(ctx, id)
	if err != nil {
		return nil, err
	}
	rootID := target.ID
	if target.ParentRequestID != nil && *target.ParentRequestID != "" {
		rootID = *target.ParentRequestID
	}
	root := target
	if rootID != target.ID {
		if r, err := s.FindProxyLog(ctx, rootID); err == nil {
			root = r
		}
	}
	var children []*ProxyLog
	if err := s.ScopedDB(ctx).Model(&ProxyLog{}).
		Where("parent_request_id = ?", root.ID).
		Order("fallback_index ASC, timestamp ASC").
		Find(&children).Error; err != nil {
		return nil, err
	}
	attempts := make([]*ProxyLog, 0, 1+len(children))
	attempts = append(attempts, root)
	attempts = append(attempts, children...)

	traceNodes := make([]TraceNode, 0, len(attempts))
	for _, attempt := range attempts {
		traceNodes = append(traceNodes, TraceFromLog(proxyLogToTraceLog(attempt)))
	}
	return &ProxyLogTraceResult{
		Root:     root,
		Attempts: attempts,
		Trace: &RequestTrace{
			RootID: root.ID,
			Nodes:  traceNodes,
		},
	}, nil
}

func proxyLogToTraceLog(p *ProxyLog) *Log {
	if p == nil {
		return &Log{}
	}
	return &Log{
		ID:                  p.ID,
		ParentRequestID:     p.ParentRequestID,
		Timestamp:           p.Timestamp,
		Provider:            p.Provider,
		Model:               p.Model,
		Alias:               p.Alias,
		ServedModel:         p.ServedModel,
		FallbackIndex:       p.FallbackIndex,
		NumberOfRetries:     p.NumberOfRetries,
		Status:              p.Status,
		Latency:             p.Latency,
		Cost:                p.Cost,
		TokenUsageParsed:    p.TokenUsageParsed,
		ErrorDetailsParsed:  p.ErrorDetailsParsed,
		PluginLogs:          p.PluginLogs,
		SelectedKeyID:       ptrStringVal(p.SelectedKeyID),
		SelectedKeyName:     ptrStringVal(p.SelectedKeyName),
		VirtualKeyID:        p.VirtualKeyID,
		VirtualKeyName:      p.VirtualKeyName,
		RoutingRuleID:       p.RoutingRuleID,
		RoutingRuleName:     p.RoutingRuleName,
		RoutingEnginesUsed:  p.RoutingEnginesUsed,
		RoutingMetadata:     p.RoutingMetadata,
	}
}

func ptrStringVal(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// SearchProxyLogsForBilling returns proxy log rows matching filters for cost recalculation jobs.
func (s *RDBLogStore) SearchProxyLogsForBilling(ctx context.Context, filters ProxyLogFilters, pagination PaginationOptions) (*ProxyLogSearchResult, error) {
	if pagination.SortBy == "" {
		pagination.SortBy = "timestamp"
	}
	if pagination.Order == "" {
		pagination.Order = "asc"
	}
	return s.SearchProxyLogs(ctx, filters, pagination)
}

// UpdateProxyLog updates scalar/cost columns on a proxy_logs row and synchronizes llm_stat_records.
func (s *RDBLogStore) UpdateProxyLog(ctx context.Context, id string, updates map[string]any) error {
	if id == "" || len(updates) == 0 {
		return nil
	}
	cleanUpdates, statUpdates := popProxyStatUpdates(updates)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&ProxyLog{}).Where("id = ?", id)
		if scope := queryscope.FromContext(ctx); scope != nil {
			q = scope(q)
		}
		if len(cleanUpdates) > 0 {
			res := q.Updates(cleanUpdates)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrNotFound
			}
		}
		return s.syncStatRecordUpdatesTx(tx, DashboardSourceProxy, id, statUpdates)
	})
}

// HasProxyLogs reports whether any proxy_logs row exists.
func (s *RDBLogStore) HasProxyLogs(ctx context.Context) (bool, error) {
	var ids []string
	if err := s.ScopedDB(ctx).Model(&ProxyLog{}).Limit(1).Pluck("id", &ids).Error; err != nil {
		return false, err
	}
	return len(ids) > 0, nil
}

// DeleteProxyLogs deletes proxy_logs rows with the given IDs.
func (s *RDBLogStore) DeleteProxyLogs(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.ScopedDB(ctx).Where("id IN ?", ids).Delete(&ProxyLog{}).Error
}

func (s *RDBLogStore) deleteProxyLogsByPredicateBatch(ctx context.Context, where string, args []any, batchSize int) (int64, error) {
	if batchSize <= 0 {
		batchSize = 1000
	}
	isSQLite := s.db.Dialector.Name() == "sqlite"
	if isSQLite && batchSize > sqliteRetentionBatchSize {
		batchSize = sqliteRetentionBatchSize
	}
	var ids []string
	if err := s.db.WithContext(ctx).Model(&ProxyLog{}).Where(where, args...).Limit(batchSize).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.db.WithContext(ctx).Where("id IN ?", ids).Delete(&ProxyLog{})
	if res.Error != nil {
		return res.RowsAffected, res.Error
	}
	if isSQLite && res.RowsAffected >= int64(batchSize) {
		sqliteYieldBetweenBatches(ctx)
	}
	return res.RowsAffected, nil
}

// DeleteProxyLogsBatch deletes up to batchSize proxy_logs rows older than cutoff.
func (s *RDBLogStore) DeleteProxyLogsBatch(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	ph, arg := timestampBound(s.db.Dialector.Name(), cutoff, cursorTimeBound)
	return s.deleteProxyLogsByPredicateBatch(ctx, "timestamp < "+ph, []any{arg}, batchSize)
}

// DeleteProxyLogsNonStreamGenerateBatch expires /antigravity proxy_logs rows whose endpoint_path
// does NOT contain "streamgenerate" (case-insensitive) and are older than cutoff.
func (s *RDBLogStore) DeleteProxyLogsNonStreamGenerateBatch(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	ph, arg := timestampBound(s.db.Dialector.Name(), cutoff, cursorTimeBound)
	return s.deleteProxyLogsByPredicateBatch(
		ctx,
		"COALESCE(proxy_scope, 'antigravity') = 'antigravity' AND LOWER(COALESCE(endpoint_path, '')) NOT LIKE '%streamgenerate%' AND timestamp < "+ph,
		[]any{arg},
		batchSize,
	)
}

// DeleteProxyLogsStreamGenerateBatch expires /antigravity streamGenerate proxy_logs rows
// (LOWER(endpoint_path) LIKE '%streamgenerate%') older than cutoff.
func (s *RDBLogStore) DeleteProxyLogsStreamGenerateBatch(ctx context.Context, cutoff time.Time, batchSize int) (int64, error) {
	ph, arg := timestampBound(s.db.Dialector.Name(), cutoff, cursorTimeBound)
	return s.deleteProxyLogsByPredicateBatch(
		ctx,
		"COALESCE(proxy_scope, 'antigravity') = 'antigravity' AND LOWER(COALESCE(endpoint_path, '')) LIKE '%streamgenerate%' AND timestamp < "+ph,
		[]any{arg},
		batchSize,
	)
}

// FlushProxyLogs removes stale in-progress proxy_logs rows older than since
// and clears matching in-progress rows from llm_stat_records.
func (s *RDBLogStore) FlushProxyLogs(ctx context.Context, since time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("status = ? AND created_at < ?", "processing", since).Delete(&ProxyLog{}).Error; err != nil {
			return err
		}
		return s.flushLLMStatRecordsTx(tx, DashboardSourceProxy, since)
	})
}
