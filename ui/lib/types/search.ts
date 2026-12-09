import { RuleGroupType } from "react-querybuilder";

export type SearchProviderType = "llm" | "service";
export type SearchServiceType = "tavily" | "exa" | "brave";
export type SearchRoutingStrategy = "priority" | "weighted" | "adaptive";
export type SearchTargetType = "service" | "llm";

export interface SearchKey {
	id?: string;
	name: string;
	value: string;
	weight: number;
	priority?: number;
	enabled?: boolean;
}

export interface SearchBudgetConfig {
	max_limit: number;
	reset_duration: string;
	current_usage?: number;
	last_reset?: string;
	cost_per_search?: number;
}

export interface SearchRateLimitConfig {
	request_max_limit: number;
	request_reset_duration: string;
	request_current_usage?: number;
	request_last_reset?: string;
}

export interface SearchProviderConfig {
	name: string;
	description?: string;
	type: SearchProviderType;
	enabled?: boolean;
	service_type?: SearchServiceType;
	base_url?: string;
	timeout_seconds?: number;
	keys?: SearchKey[];
	llm_provider?: string;
	models?: string[];
	budget?: SearchBudgetConfig | null;
	rate_limit?: SearchRateLimitConfig | null;
	created_at?: string;
	updated_at?: string;
}

export interface GetSearchProvidersResponse {
	providers: SearchProviderConfig[];
	count: number;
	total_count: number;
}

export interface SearchLLMTargetKey {
	id: string;
	name: string;
}

export interface SearchLLMTargetProvider {
	provider: string;
	models: string[];
	keys: SearchLLMTargetKey[];
}

export interface GetSearchLLMTargetsResponse {
	providers: SearchLLMTargetProvider[];
}

export interface ValidateSearchCELResponse {
	valid: boolean;
	error?: string;
}

export interface SearchRoutingTarget {
	target_type?: SearchTargetType;
	provider: string;
	model?: string;
	key_id?: string;
	weight: number;
	priority?: number;
}

export interface SearchRoutingFallback {
	target_type?: SearchTargetType;
	provider: string;
	model?: string;
	key_id?: string;
}

export interface SearchRoutingRule {
	id: string;
	name: string;
	description: string;
	enabled: boolean;
	cel_expression: string;
	strategy: SearchRoutingStrategy;
	targets: SearchRoutingTarget[];
	fallbacks?: SearchRoutingFallback[];
	scope: "global" | "virtual_key" | "team" | "customer" | "user";
	scope_id?: string;
	priority: number;
	query?: RuleGroupType;
	created_at: string;
	updated_at: string;
}

export interface CreateSearchRoutingRuleRequest {
	name: string;
	description?: string;
	enabled?: boolean;
	cel_expression?: string;
	strategy?: SearchRoutingStrategy;
	targets: SearchRoutingTarget[];
	fallbacks?: SearchRoutingFallback[];
	scope: string;
	scope_id?: string;
	priority: number;
	query?: RuleGroupType;
}

export type UpdateSearchRoutingRuleRequest = Partial<CreateSearchRoutingRuleRequest>;

export interface GetSearchRoutingRulesParams {
	limit?: number;
	offset?: number;
	search?: string;
}

export interface GetSearchRoutingRulesResponse {
	rules: SearchRoutingRule[];
	count: number;
	total_count: number;
	limit: number;
	offset: number;
}

export const SEARCH_SERVICE_OPTIONS: Array<{ value: SearchServiceType; label: string; defaultBaseUrl: string; defaultCost: number }> = [
	{ value: "tavily", label: "Tavily", defaultBaseUrl: "https://api.tavily.com", defaultCost: 0.008 },
	{ value: "exa", label: "Exa", defaultBaseUrl: "https://api.exa.ai", defaultCost: 0.005 },
	{ value: "brave", label: "Brave Search", defaultBaseUrl: "https://api.search.brave.com", defaultCost: 0.005 },
];
