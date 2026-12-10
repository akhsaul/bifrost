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
	if (rule.target_provider || rule.target_model || rule.target_key_id) {
		return [
			{
				provider: rule.target_provider || undefined,
				model: rule.target_model || undefined,
				key_id: rule.target_key_id || undefined,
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
	if (rule.strategy === "group_adaptive") {
		const cardMap = new Map<string, ProxyTargetFormData>();
		for (const [index, t] of resolved.entries()) {
			const cardKey = `${t.provider || ""}|${t.key_id || ""}`;
			const prio = t.priority ?? index + 1;
			const rowModels: NonNullable<ProxyTargetFormData["models"]> =
				t.models && t.models.length > 0
					? t.models.map((m, idx) => ({ model: m.model, priority: m.priority || idx + 1 }))
					: t.model
						? [{ model: t.model, priority: t.priority ?? 1 }]
						: [];
			const existing = cardMap.get(cardKey);
			if (existing) {
				if (rowModels.length > 0) {
					const seenModels = new Set((existing.models || []).map((m) => m.model));
					const merged = [...(existing.models || [])];
					for (const rm of rowModels) {
						if (!seenModels.has(rm.model)) {
							seenModels.add(rm.model);
							merged.push(rm);
						}
					}
					merged.sort((a, b) => a.priority - b.priority);
					existing.models = merged;
					existing.model = merged[0]?.model || existing.model;
				}
			} else {
				const sortedModels = [...rowModels].sort((a, b) => a.priority - b.priority);
				cardMap.set(cardKey, {
					provider: t.provider || "",
					model: sortedModels[0]?.model || t.model || "",
					models: sortedModels,
					key_id: t.key_id || "",
					weight: t.weight ?? 1.0,
					priority: prio,
					ttft_timeout_ms: t.ttft_timeout_ms ?? undefined,
				});
			}
		}
		return Array.from(cardMap.values());
	}
	return resolved.map((t, index) => ({
		provider: t.provider || "",
		model: t.model || "",
		models: t.models,
		key_id: t.key_id || "",
		weight: t.weight ?? 1.0,
		priority: t.priority ?? index + 1,
		ttft_timeout_ms: t.ttft_timeout_ms ?? undefined,
	}));
}

export function getNextTargetPriority(targets: Array<{ priority?: number }>): number {
	return targets.reduce((max, t) => Math.max(max, Number.isInteger(t.priority) ? (t.priority ?? 0) : 0), 0) + 1;
}

export function computeProxyTotalWeight(targets: ProxyTargetFormData[], strategy: string): number {
	if (strategy !== "group_adaptive") {
		return targets.reduce((sum, t) => sum + (t.weight || 0), 0);
	}
	const seenCards = new Set<string>();
	let total = 0;
	for (const t of targets) {
		const cardKey = `${(t.provider || "").trim().toLowerCase()}|${(t.key_id || "").trim()}`;
		if (!seenCards.has(cardKey)) {
			seenCards.add(cardKey);
			total += t.weight || 0;
		}
	}
	return total;
}

export function validateProxyTargets(targets: ProxyTargetFormData[], strategy: string): string | null {
	if (targets.length === 0) {
		return "At least one target is required";
	}
	const seenIdentities = new Set<string>();
	const seenPriorities = new Set<number>();
	const seenGroupModelPriorities = new Map<string, Set<number>>();

	if (strategy === "priority") {
		for (const t of targets) {
			if (t.priority == null || !Number.isInteger(t.priority) || t.priority < 1) {
				return "Each target priority must be an integer >= 1";
			}
			if (seenPriorities.has(t.priority)) {
				return `Duplicate target priority ${t.priority}. Each target must have a unique priority.`;
			}
			seenPriorities.add(t.priority);
		}
	} else {
		for (const t of targets) {
			if (t.weight <= 0) {
				return "Each target weight must be greater than 0";
			}
		}
		const totalWeight = computeProxyTotalWeight(targets, strategy);
		if (Math.abs(totalWeight - 1) > 0.001) {
			return `Target weights must sum to 1 (currently ${totalWeight.toFixed(4)})`;
		}
	}

	for (const t of targets) {
		const provider = (t.provider || "").trim().toLowerCase();
		const keyID = (t.key_id || "").trim();
		const cardKey = `${provider}|${keyID}`;

		if (strategy === "group_adaptive" && t.models && t.models.length > 0) {
			let cardPrios = seenGroupModelPriorities.get(cardKey);
			if (!cardPrios) {
				cardPrios = new Set<number>();
				seenGroupModelPriorities.set(cardKey, cardPrios);
			}
			for (const m of t.models) {
				const model = (m.model || "").trim().toLowerCase();
				if (!Number.isInteger(m.priority) || m.priority < 1) {
					return "Each model priority must be an integer >= 1";
				}
				if (cardPrios.has(m.priority)) {
					return `Duplicate model priority ${m.priority} for provider "${t.provider || "(incoming)"}"`;
				}
				cardPrios.add(m.priority);
				const identity = `${provider}|${model}|${keyID}`;
				if (seenIdentities.has(identity)) {
					return `Duplicate target entry for provider "${t.provider || "(incoming)"}", model "${m.model || "(incoming)"}"`;
				}
				seenIdentities.add(identity);
			}
		} else {
			const model = (t.model || "").trim().toLowerCase();
			const identity = `${provider}|${model}|${keyID}`;
			if (seenIdentities.has(identity)) {
				return `Duplicate target entry for provider "${t.provider || "(incoming)"}", model "${t.model || "(incoming)"}"`;
			}
			seenIdentities.add(identity);
		}
	}
	return null;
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
		(t) => (t.provider && t.provider.toLowerCase().includes(q)) || (t.model && t.model.toLowerCase().includes(q)),
	);
}