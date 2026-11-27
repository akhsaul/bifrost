/**
 * Proxy Rules Type Definitions
 * Defines all TypeScript interfaces for the Antigravity proxy rules feature
 */

import { RuleGroupType } from "react-querybuilder";
import { RoutingFallbackFormData, RoutingFallbackWire, RoutingStrategy, TargetModelItem } from "./routingRules";

export type ProxyReasoningEffort = "" | "low" | "medium" | "high" | "xhigh";

export const PROXY_REASONING_EFFORTS: Array<{ value: ProxyReasoningEffort; label: string }> = [
	{ value: "", label: "Automatic / Client Default" },
	{ value: "low", label: "Low" },
	{ value: "medium", label: "Medium" },
	{ value: "high", label: "High" },
	{ value: "xhigh", label: "X-High" },
];

export interface ProxyTarget {
	id?: string;
	provider?: string;
	model?: string;
	models?: TargetModelItem[];
	key_id?: string;
	weight: number;
	priority?: number;
	ttft_timeout_ms?: number | null;
	reasoning_effort?: string;
}

export interface ProxyTargetFormData {
	provider: string;
	model: string;
	models?: TargetModelItem[];
	key_id: string;
	weight: number;
	priority?: number;
	ttft_timeout_ms?: number;
	reasoning_effort: string;
}

export interface ProxyRule {
	id: string;
	name: string;
	description?: string;
	enabled: boolean;
	strategy?: RoutingStrategy;
	priority: number;
	cel_expression: string;
	query?: RuleGroupType | Record<string, any>;
	targets?: ProxyTarget[];
	fallbacks?: RoutingFallbackWire[];
	scope?: "global" | "team" | "customer" | "virtual_key" | "user";
	scope_id?: string;
	chain_rule?: boolean;

	// Legacy scalar fields retained for backwards compatibility
	target_provider?: string;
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
	strategy?: RoutingStrategy;
	priority?: number;
	cel_expression: string;
	query?: Record<string, any>;
	targets?: ProxyTarget[];
	fallbacks?: RoutingFallbackWire[];
	scope?: string;
	scope_id?: string;
	chain_rule?: boolean;

	// Legacy scalar fields
	target_provider?: string;
	target_model?: string;
	target_reasoning_effort?: string;
	target_key_id?: string;
}

export interface UpdateProxyRuleRequest {
	name?: string;
	description?: string;
	enabled?: boolean;
	strategy?: RoutingStrategy;
	priority?: number;
	cel_expression?: string;
	query?: Record<string, any>;
	targets?: ProxyTarget[];
	fallbacks?: RoutingFallbackWire[];
	scope?: string;
	scope_id?: string;
	chain_rule?: boolean;

	// Legacy scalar fields
	target_provider?: string;
	target_model?: string;
	target_reasoning_effort?: string;
	target_key_id?: string;
}

export interface ProxyRuleFormData {
	name: string;
	description: string;
	enabled: boolean;
	strategy: RoutingStrategy;
	priority: number;
	cel_expression: string;
	fallbacks: RoutingFallbackFormData[];
	ttft_timeout_ms: string;
	scope: string;
	scope_id: string;
	chain_rule: boolean;
}

export const DEFAULT_PROXY_TARGET: ProxyTargetFormData = {
	provider: "",
	model: "",
	key_id: "",
	weight: 1,
	priority: 1,
	reasoning_effort: "",
};
