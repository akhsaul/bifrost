import { describe, expect, it } from "vitest";
import { baseProxyFields, getProxyFields, mergedProxyFields } from "@/lib/config/celFieldsProxy";
import { convertRuleGroupToCEL } from "@/lib/utils/celConverterRouting";
import { formatProxyTargetLabel, matchesProxyRuleSearch, resolveProxyRuleTargets } from "./proxyRules.utils";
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
});
