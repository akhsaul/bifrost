/**
 * Proxy Rules Type Definitions
 * Defines all TypeScript interfaces for the Antigravity proxy rules feature
 */

export interface ProxyRule {
	id: string;
	name: string;
	description?: string;
	enabled: boolean;
	priority: number;
	cel_expression: string;
	query?: Record<string, any>;
	target_provider: string;
	target_model?: string;
	target_reasoning_effort?: string;
	target_key_id?: string;
	created_at: string;
	updated_at: string;
}

export interface GetProxyRulesResponse {
	rules: ProxyRule[];
	count: number;
}

export interface CreateProxyRuleRequest {
	name: string;
	description?: string;
	enabled?: boolean;
	priority?: number;
	cel_expression: string;
	query?: Record<string, any>;
	target_provider: string;
	target_model?: string;
	target_reasoning_effort?: string;
	target_key_id?: string;
}

export interface UpdateProxyRuleRequest {
	name?: string;
	description?: string;
	enabled?: boolean;
	priority?: number;
	cel_expression?: string;
	query?: Record<string, any>;
	target_provider?: string;
	target_model?: string;
	target_reasoning_effort?: string;
	target_key_id?: string;
}
