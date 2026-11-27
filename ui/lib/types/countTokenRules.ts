/**
 * Count Token Rules Type Definitions
 * Defines TypeScript interfaces for dedicated POST /v1/count_tokens routing rules
 */

export interface CountTokenRule {
	id: string;
	name: string;
	description?: string;
	enabled: boolean;
	priority: number;
	cel_expression: string;
	query?: Record<string, any>;
	target_provider: string;
	target_model?: string;
	target_key_id?: string;
	created_at: string;
	updated_at: string;
}

export interface GetCountTokenRulesResponse {
	rules: CountTokenRule[];
	count: number;
}

export interface CreateCountTokenRuleRequest {
	name: string;
	description?: string;
	enabled?: boolean;
	priority?: number;
	cel_expression: string;
	query?: Record<string, any>;
	target_provider: string;
	target_model?: string;
	target_key_id?: string;
}

export interface UpdateCountTokenRuleRequest {
	name?: string;
	description?: string;
	enabled?: boolean;
	priority?: number;
	cel_expression?: string;
	query?: Record<string, any>;
	clear_query?: boolean;
	target_provider?: string;
	target_model?: string;
	target_key_id?: string;
}