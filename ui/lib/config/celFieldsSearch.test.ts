import { describe, expect, it } from "vitest";
import {
	baseSearchRoutingFields,
	convertSearchRuleGroupToCEL,
	SEARCH_CEL_VARIABLES_REFERENCE,
} from "./celFieldsSearch";

describe("celFieldsSearch", () => {
	it("exposes canonical CEL variables including aliases and governance metadata", () => {
		const names = new Set(SEARCH_CEL_VARIABLES_REFERENCE.map((v) => v.name));
		for (const required of [
			"model",
			"provider",
			"headers",
			"query_params",
			"request.path",
			"request.method",
			"request.type",
			"request.stream",
			"request.has_other_tools",
			"reasoning_effort",
			"search_query",
			"search_depth",
			"topic",
			"time_range",
			"country",
			"budget_used",
			"tokens_used",
			"virtual_key_id",
			"virtual_key_name",
			"team_id",
		]) {
			expect(names.has(required)).toBe(true);
		}
		expect(baseSearchRoutingFields.length).toBeGreaterThanOrEqual(15);
	});

	it("converts visual rule groups into cel-go compatible expressions", () => {
		const expr = convertSearchRuleGroupToCEL({
			combinator: "and",
			rules: [
				{ field: "model", operator: "=", value: "gemini-3.5-flash-lite" },
				{ field: "budget_used", operator: ">", value: "80" },
				{ field: "request.stream", operator: "=", value: "true" },
				{ field: "headers", operator: "=", value: "x-tier:pro" },
				{ field: "search_query", operator: "contains", value: "pricing" },
			],
		});
		expect(expr).toBe(
			'model == "gemini-3.5-flash-lite" && budget_used > 80.0 && request.stream == true && ("x-tier" in headers && headers["x-tier"] == "pro") && search_query.contains("pricing")',
		);
	});

	it("handles nested OR groups and key presence operators", () => {
		const expr = convertSearchRuleGroupToCEL({
			combinator: "or",
			rules: [
				{ field: "query_params", operator: "notNull", value: "debug" },
				{
					combinator: "and",
					rules: [
						{ field: "topic", operator: "in", value: ["news", "finance"] },
						{ field: "country", operator: "=", value: "US" },
					],
				},
			],
		});
		expect(expr).toBe('"debug" in query_params || (topic in ["news", "finance"] && country == "US")');
	});
});
