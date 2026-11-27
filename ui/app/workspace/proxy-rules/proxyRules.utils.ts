/**
 * Pure helper functions for proxy rules normalization, formatting, and search filtering.
 */

import { getProviderLabel } from "@/lib/constants/logs";
import { DEFAULT_PROXY_TARGET, ProxyRule, ProxyTarget, ProxyTargetFormData } from "@/lib/types/proxyRules";

/** Resolves effective targets from either rule.targets or legacy scalar target_provider fields. */
export function resolveProxyRuleTargets(rule: ProxyRule): ProxyTarget[] {
	if (rule.targets && rule.targets.length > 0) {
		return rule.targets;
	}
	if (rule.target_provider || rule.target_model || rule.target_key_id || rule.target_reasoning_effort) {
		return [
			{
				provider: rule.target_provider || undefined,
				model: rule.target_model || undefined,
				key_id: rule.target_key_id || undefined,
				reasoning_effort: rule.target_reasoning_effort || undefined,
				weight: 1.0,
				priority: 1,
			},
		];
	}
	return [];
}

/** Converts API rule targets into editable form target rows. */
export function toProxyTargetFormData(rule?: ProxyRule | null): ProxyTargetFormData[] {
	if (!rule) {
		return [{ ...DEFAULT_PROXY_TARGET }];
	}
	const resolved = resolveProxyRuleTargets(rule);
	if (resolved.length === 0) {
		return [{ ...DEFAULT_PROXY_TARGET }];
	}
	return resolved.map((t, index) => ({
		provider: t.provider || "",
		model: t.model || "",
		models: t.models,
		key_id: t.key_id || "",
		weight: t.weight ?? 1.0,
		priority: t.priority ?? index + 1,
		ttft_timeout_ms: t.ttft_timeout_ms ?? undefined,
		reasoning_effort: t.reasoning_effort || "",
	}));
}

/** Formats a single target for compact display (e.g. "Zed / gpt-5-nano" or "Incoming Provider"). */
export function formatProxyTargetLabel(target: ProxyTarget): string {
	const providerLabel = target.provider ? getProviderLabel(target.provider) : "Incoming Provider";
	if (target.model) {
		return `${providerLabel} / ${target.model}`;
	}
	return providerLabel;
}

/** Summarizes a rule's targets and search keywords for table rendering and filtering. */
export function matchesProxyRuleSearch(rule: ProxyRule, searchQuery: string): boolean {
	const q = searchQuery.trim().toLowerCase();
	if (!q) return true;
	if (
		rule.name.toLowerCase().includes(q) ||
		(rule.description && rule.description.toLowerCase().includes(q)) ||
		rule.cel_expression.toLowerCase().includes(q) ||
		(rule.strategy && rule.strategy.toLowerCase().includes(q)) ||
		(rule.scope && rule.scope.toLowerCase().includes(q)) ||
		(rule.scope_id && rule.scope_id.toLowerCase().includes(q))
	) {
		return true;
	}
	return resolveProxyRuleTargets(rule).some(
		(t) =>
			(t.provider && t.provider.toLowerCase().includes(q)) ||
			(t.model && t.model.toLowerCase().includes(q)) ||
			(t.reasoning_effort && t.reasoning_effort.toLowerCase().includes(q)),
	);
}
