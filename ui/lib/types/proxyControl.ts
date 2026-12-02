import type { RedactedDBKey, VirtualKey } from "./governance";
import type {
	BifrostError,
	CacheMetadata,
	ChatMessage,
	CostBreakdown,
	CostHistogramResponse,
	GuardrailMetadata,
	LatencyHistogramResponse,
	LLMUsage,
	LogsHistogramResponse,
	ModelParameters,
	RecalcJobStatus,
	RecalculateCostResponse,
	ResponsesMessage,
	RoutingMetadata,
	TokenHistogramResponse,
	Tool,
	ToolCall,
} from "./logs";
import type { RoutingRule } from "./routingRules";

export type ProxyEntryChannel = "inference" | "chat" | "passthrough" | "forward_proxy";
export type ProxyDisposition = "routed" | "passthrough" | "tunneled" | "blocked" | "error";
export type ProxyLogStatus = "processing" | "success" | "blocked" | "error" | "cancelled";
export type ProxyBlockAction = "block_403" | "silent_200" | "silent_204" | "refuse_tunnel";

export interface ProxyLog {
	id: string;
	timestamp: string;
	created_at: string;
	proxy_scope: string;
	entry_channel: ProxyEntryChannel;
	http_method: string;
	target_domain: string;
	endpoint_path: string;
	raw_query?: string;
	disposition: ProxyDisposition;
	status: ProxyLogStatus;
	status_code: number;
	stream: boolean;
	latency?: number;
	upstream_latency?: number;
	overhead_latency?: number;
	bytes_in: number;
	bytes_out: number;
	provider?: string;
	model?: string;
	alias?: string;
	served_model?: string;
	object_type?: string;
	is_passthrough?: boolean;
	parent_request_id?: string;
	fallback_index?: number;
	number_of_retries?: number;
	selected_key_id?: string;
	selected_key_name?: string;
	selected_key?: RedactedDBKey;
	routing_rule_id?: string;
	routing_rule_name?: string;
	routing_rule?: RoutingRule;
	model_router_id?: string;
	model_router_name?: string;
	routing_engines_used?: string[];
	complexity_tier?: string;
	complexity_mechanism?: string;
	app?: string;
	session_id?: string;
	agent_correlation_id?: string;
	matched_rule_id?: string;
	matched_rule_name?: string;
	block_rule_id?: string;
	block_rule_name?: string;
	block_action?: ProxyBlockAction | string;
	linked_log_id?: string;
	user_agent?: string;
	client_ip?: string;
	virtual_key_id?: string;
	virtual_key_name?: string;
	virtual_key?: VirtualKey;
	request_headers?: Record<string, string>;
	outgoing_headers?: Record<string, string>;
	request_body?: string;
	response_body?: string;
	raw_request?: string;
	raw_response?: string;
	input_history?: ChatMessage[];
	responses_input_history?: ResponsesMessage[];
	output_message?: ChatMessage;
	responses_output?: ResponsesMessage[];
	params?: ModelParameters;
	tools?: Tool[];
	tool_calls?: ToolCall[];
	tool_call_names?: string[];
	stop_reason?: string;
	token_usage?: LLMUsage;
	prompt_tokens?: number;
	completion_tokens?: number;
	total_tokens?: number;
	cached_read_tokens?: number;
	cost?: number;
	input_cost?: number;
	output_cost?: number;
	additional_cost?: number;
	cost_breakdown?: CostBreakdown;
	cache_debug?: CacheMetadata;
	guardrail_debug?: GuardrailMetadata;
	routing_metadata?: RoutingMetadata;
	metadata?: Record<string, unknown>;
	plugin_logs?: string;
	error_message?: string;
	error_details?: BifrostError;
	content_summary?: string;
	content_hidden: boolean;
	is_large_payload_request?: boolean;
	is_large_payload_response?: boolean;
	has_object?: boolean;
	// Aggregates over fallback children when grouped/roots_only is enabled
	child_count?: number;
	children_cost?: number;
	children_tokens?: number;
}

export type DisplayProxyLog = ProxyLog & {
	__chainChild?: boolean;
	__depth?: 1 | 2;
	__isLast?: boolean;
};

export interface ProxyLogFilters {
	proxy_scope?: string;
	status?: ProxyLogStatus[];
	dispositions?: ProxyDisposition[];
	entry_channels?: ProxyEntryChannel[];
	target_domains?: string[];
	http_methods?: string[];
	endpoint_path?: string;
	search?: string;
	content_search?: string;
	request_id?: string;
	parent_request_id?: string;
	roots_only?: boolean;
	block_rule_ids?: string[];
	matched_rule_ids?: string[];
	providers?: string[];
	models?: string[];
	aliases?: string[];
	objects?: string[];
	selected_key_ids?: string[];
	virtual_key_ids?: string[];
	routing_rule_ids?: string[];
	model_router_ids?: string[];
	routing_engine_used?: string[];
	apps?: string[];
	user_agents?: string[];
	stop_reasons?: string[];
	tool_call_names?: string[];
	complexity_tiers?: string[];
	complexity_mechanisms?: string[];
	cache_hit_types?: string[];
	stream?: boolean;
	missing_cost_only?: boolean;
	min_latency?: number;
	max_latency?: number;
	min_tokens?: number;
	max_tokens?: number;
	min_cost?: number;
	max_cost?: number;
	metadata_filters?: Record<string, string[]>;
	start_time?: string;
	end_time?: string;
	period?: string;
	timezone?: string;
}

export interface ProxyLogPagination {
	limit: number;
	offset: number;
	sort_by: "timestamp" | "latency" | "tokens" | "cost";
	order: "asc" | "desc";
	total_count?: number;
}

export interface ProxyLogStats {
	total_requests: number;
	success_count: number;
	blocked_count: number;
	error_count: number;
	routed_count: number;
	passthrough_count: number;
	tunneled_count: number;
	average_latency: number;
	total_bytes: number;
	total_tokens: number;
	prompt_tokens?: number;
	completion_tokens?: number;
	total_cost: number;
}

export interface ProxyLogSearchResponse {
	logs: ProxyLog[];
	pagination: ProxyLogPagination & { total_count: number };
	stats: ProxyLogStats;
	has_logs: boolean;
}

export interface ProxyLogFilterRuleOption {
	id: string;
	name: string;
}

export interface ProxyLogFilterData {
	target_domains: string[];
	http_methods: string[];
	entry_channels: ProxyEntryChannel[];
	dispositions: ProxyDisposition[];
	block_rules: ProxyLogFilterRuleOption[];
	matched_rules: ProxyLogFilterRuleOption[];
	providers?: string[];
	models?: string[];
	aliases?: string[];
	selected_keys?: RedactedDBKey[];
	virtual_keys?: VirtualKey[];
	routing_rules?: RoutingRule[];
	routing_engines?: string[];
	stop_reasons?: string[];
	tool_call_names?: string[];
	apps?: string[];
	user_agents?: string[];
	metadata_keys?: Record<string, string[]>;
}

export interface ProxyLogTraceResponse {
	root?: ProxyLog;
	attempts?: ProxyLog[];
	[key: string]: unknown;
}

export interface ProxyRetentionSettings {
	proxy_log_retention_days: number;
	proxy_stream_generate_retention_days: number;
}

export type ProxyLogsHistogramResponse = LogsHistogramResponse;
export type ProxyTokenHistogramResponse = TokenHistogramResponse;
export type ProxyCostHistogramResponse = CostHistogramResponse;
export type ProxyLatencyHistogramResponse = LatencyHistogramResponse;
export type ProxyRecalculateCostResponse = RecalculateCostResponse;
export type ProxyRecalcJobStatus = RecalcJobStatus;

export interface ProxyBlockRule {
	id: string;
	name: string;
	description?: string;
	enabled: boolean;
	priority: number;
	target_domain: string;
	endpoint_path: string;
	http_method: string;
	action: ProxyBlockAction;
	response_body?: string | null;
	created_at: string;
	updated_at: string;
}

export interface GetProxyBlockRulesResponse {
	rules: ProxyBlockRule[];
	count: number;
}

export interface CreateProxyBlockRuleRequest {
	name: string;
	description?: string;
	enabled?: boolean;
	priority?: number;
	target_domain?: string;
	endpoint_path?: string;
	http_method?: string;
	action: ProxyBlockAction;
	response_body?: string | null;
}

export interface UpdateProxyBlockRuleRequest {
	name?: string;
	description?: string;
	enabled?: boolean;
	priority?: number;
	target_domain?: string;
	endpoint_path?: string;
	http_method?: string;
	action?: ProxyBlockAction;
	response_body?: string | null;
}

export interface ProxyCAInfo {
	enabled: boolean;
	ca_cert_path?: string;
}
