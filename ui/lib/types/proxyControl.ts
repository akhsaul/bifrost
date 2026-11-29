export type ProxyEntryChannel = "inference" | "chat" | "passthrough" | "forward_proxy";
export type ProxyDisposition = "routed" | "passthrough" | "tunneled" | "blocked" | "error";
export type ProxyLogStatus = "success" | "blocked" | "error" | "cancelled";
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
	bytes_in: number;
	bytes_out: number;
	provider?: string;
	model?: string;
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
	request_headers?: Record<string, string>;
	outgoing_headers?: Record<string, string>;
	request_body?: string;
	response_body?: string;
	error_message?: string;
	content_hidden: boolean;
}

export interface ProxyLogFilters {
	proxy_scope?: string;
	status?: ProxyLogStatus[];
	dispositions?: ProxyDisposition[];
	entry_channels?: ProxyEntryChannel[];
	target_domains?: string[];
	http_methods?: string[];
	endpoint_path?: string;
	search?: string;
	block_rule_ids?: string[];
	matched_rule_ids?: string[];
	start_time?: string;
	end_time?: string;
}

export interface ProxyLogPagination {
	limit: number;
	offset: number;
	sort_by: "timestamp" | "latency";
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
}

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
