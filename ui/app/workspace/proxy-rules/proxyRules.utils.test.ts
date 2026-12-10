import { describe, expect, it } from "vitest";
import { baseProxyFields, getProxyFields, mergedProxyFields } from "@/lib/config/celFieldsProxy";
import { convertRuleGroupToCEL } from "@/lib/utils/celConverterRouting";
import {
	computeProxyTotalWeight,
	formatProxyTargetLabel,
	matchesProxyRuleSearch,
	resolveProxyRuleTargets,
	toProxyTargetFormData,
	validateProxyTargets,
} from "./proxyRules.utils";
import type { ProxyRule } from "@/lib/types/proxyRules";

describe("proxy CEL fields and utilities", () => {
	it("merges proxy and routing fields without duplicate model or headers entries and proxy wins", () => {
		const modelFields = mergedProxyFields.filter((f) => f.name === "model");
		const headerFields = mergedProxyFields.filter((f) => f.name === "headers");
		expect(modelFields).toHaveLength(1);
		expect(headerFields).toHaveLength(1);
		expect(modelFields[0]?.label).toBe("Requested Model");
		expect(headerFields[0]?.label).toBe("Header");

		const bodyField = baseProxyFields.find((f) => f.name === "body");
		expect(bodyField).toBeDefined();
		expect(bodyField?.inputType).toBe("keyValue");
		expect(bodyField?.operators).toEqual(["=", "!=", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"]);

		const dynamicFields = getProxyFields(["openai", "antigravity"], ["gemini-3-flash"]);
		const providerField = dynamicFields.find((f) => f.name === "provider");
		expect(providerField?.values?.some((v) => v.name === "openai")).toBe(true);
		const modelField = dynamicFields.find((f) => f.name === "model");
		expect(modelField?.values?.some((v) => v.name === "gemini-3-flash")).toBe(true);
	});

	it("converts body keyValue operators into valid CEL expressions", () => {
		expect(
			convertRuleGroupToCEL({
				combinator: "and",
				rules: [
					{ field: "body", operator: "=", value: "model:gemini-3-flash" },
					{ field: "body", operator: "contains", value: "agent:research" },
					{ field: "body", operator: "notNull", value: "request" },
					{ field: "body", operator: "null", value: "debug" },
				],
			}),
		).toBe(`body["model"] == "gemini-3-flash" && body["agent"].contains("research") && "request" in body && !("debug" in body)`);
	});

	it("normalizes legacy scalar proxy rules and formats multi-target search labels", () => {
		const legacyRule: ProxyRule = {
			id: "r1",
			name: "Legacy",
			enabled: true,
			priority: 1,
			cel_expression: "true",
			target_provider: "zed",
			target_model: "gpt-5-nano",
			created_at: "",
			updated_at: "",
		};
		const targets = resolveProxyRuleTargets(legacyRule);
		expect(targets).toHaveLength(1);
		expect("reasoning_effort" in targets[0]).toBe(false);
		expect(formatProxyTargetLabel(targets[0])).toContain("gpt-5-nano");
		expect(matchesProxyRuleSearch(legacyRule, "gpt-5")).toBe(true);
		expect(matchesProxyRuleSearch(legacyRule, "nonexistent")).toBe(false);
	});

	it("regroups group_adaptive targets by (provider, key_id) on edit and preserves priority order", () => {
		const rule: ProxyRule = {
			id: "ga-1",
			name: "Group Adaptive",
			enabled: true,
			strategy: "group_adaptive",
			priority: 1,
			cel_expression: "true",
			targets: [
				{ provider: "openrouter", model: "hy3", key_id: "k1", weight: 0.6, priority: 2 },
				{ provider: "openrouter", model: "qwen", key_id: "k1", weight: 0.6, priority: 1 },
				{ provider: "openrouter", model: "llama", key_id: "k2", weight: 0.4, priority: 1 },
			],
			created_at: "",
			updated_at: "",
		};

		const formTargets = toProxyTargetFormData(rule);
		expect(formTargets).toHaveLength(2);
		expect(formTargets[0]?.key_id).toBe("k1");
		expect(formTargets[0]?.models).toEqual([
			{ model: "qwen", priority: 1 },
			{ model: "hy3", priority: 2 },
		]);
		expect(formTargets[1]?.key_id).toBe("k2");
		expect(computeProxyTotalWeight(formTargets, "group_adaptive")).toBeCloseTo(1.0);
		expect(validateProxyTargets(formTargets, "group_adaptive")).toBeNull();
	});

	it("rejects duplicate priorities, duplicate targets, and duplicate group_adaptive model priorities", () => {
		expect(
			validateProxyTargets(
				[
					{ provider: "openai", model: "gpt-4o", key_id: "", weight: 1, priority: 2 },
					{ provider: "anthropic", model: "claude-sonnet-4", key_id: "", weight: 1, priority: 2 },
				],
				"priority",
			),
		).toContain("Duplicate target priority 2");

		expect(
			validateProxyTargets(
				[
					{ provider: "openai", model: "gpt-4o", key_id: "", weight: 1, priority: 1 },
					{ provider: "anthropic", model: "claude-sonnet-4", key_id: "", weight: 1, priority: 2 },
				],
				"priority",
			),
		).toBeNull();

		expect(
			validateProxyTargets(
				[
					{ provider: "openai", model: "gpt-4o", key_id: "", weight: 0.5, priority: 1 },
					{ provider: "openai", model: "gpt-4o", key_id: "", weight: 0.5, priority: 2 },
				],
				"weighted",
			),
		).toContain("Duplicate target entry");

		expect(
			validateProxyTargets(
				[
					{
						provider: "openrouter",
						model: "qwen",
						key_id: "k1",
						weight: 1,
						models: [
							{ model: "qwen", priority: 1 },
							{ model: "hy3", priority: 1 },
						],
					},
				],
				"group_adaptive",
			),
		).toContain("Duplicate model priority 1");
	});
});