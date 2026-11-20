/**
 * CEL Fields Configuration for Search Routing Rules
 * Defines available fields for building search routing rule expressions
 */

import { CELFieldDefinition } from "@/lib/config/celFieldsRouting";

export const baseSearchRoutingFields: CELFieldDefinition[] = [
	{
		name: "query",
		label: "Search Query",
		placeholder: "e.g., latest AI news",
		inputType: "text",
		valueEditorType: "text",
		operators: ["contains", "=", "!=", "beginsWith", "endsWith", "matches"],
		defaultOperator: "contains",
		description: "The incoming search query text.",
	},
	{
		name: "topic",
		label: "Topic",
		placeholder: "Select topic",
		inputType: "select",
		valueEditorType: (operator: string) => (operator === "matches" ? "text" : "select"),
		operators: ["=", "!=", "in", "notIn", "matches"],
		defaultOperator: "=",
		values: [
			{ name: "general", label: "General" },
			{ name: "news", label: "News" },
		],
		description: "Search topic category (general or news).",
	},
	{
		name: "search_depth",
		label: "Search Depth",
		placeholder: "Select search depth",
		inputType: "select",
		valueEditorType: (operator: string) => (operator === "matches" ? "text" : "select"),
		operators: ["=", "!=", "in", "notIn", "matches"],
		defaultOperator: "=",
		values: [
			{ name: "basic", label: "Basic" },
			{ name: "advanced", label: "Advanced" },
		],
		description: "Search depth mode (basic or advanced).",
	},
	{
		name: "time_range",
		label: "Time Range",
		placeholder: "Select time range",
		inputType: "select",
		valueEditorType: (operator: string) => (operator === "matches" ? "text" : "select"),
		operators: ["=", "!=", "in", "notIn", "null", "notNull"],
		defaultOperator: "=",
		values: [
			{ name: "day", label: "Day" },
			{ name: "week", label: "Week" },
			{ name: "month", label: "Month" },
			{ name: "year", label: "Year" },
		],
		description: "Time range filter on the search request.",
	},
	{
		name: "country",
		label: "Country",
		placeholder: "e.g., US, ID, GB",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "in", "notIn", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "ISO country code for localized search.",
	},
	{
		name: "provider",
		label: "Search Provider",
		placeholder: "Select search provider",
		inputType: "select",
		valueEditorType: (operator: string) => (operator === "matches" ? "text" : "select"),
		operators: ["=", "!=", "in", "notIn", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "Explicit search provider requested by the client.",
	},
	{
		name: "model",
		label: "Model",
		placeholder: "e.g., gemini-3.8-flash",
		inputType: "text",
		valueEditorType: (operator: string) =>
			operator === "=" || operator === "!=" || operator === "in" || operator === "notIn" ? "select" : "text",
		operators: ["=", "!=", "in", "notIn", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "Explicit model requested for LLM-backed search.",
	},
	{
		name: "headers",
		label: "Header",
		placeholder: "e.g., x-env, authorization (use lowercase)",
		inputType: "keyValue",
		valueEditorType: "keyValue",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "HTTP request headers (format: header_name:value).",
	},
	{
		name: "params",
		label: "Query Parameter",
		placeholder: "e.g., api_key, user_id",
		inputType: "keyValue",
		valueEditorType: "keyValue",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "HTTP query parameters.",
	},
];

/**
 * Get search routing fields populated with dynamic search providers and models.
 */
export function getSearchRoutingFields(providers: string[] = [], models: string[] = []): CELFieldDefinition[] {
	const providerValues =
		providers.length > 0
			? providers.map((provider) => ({
					name: provider,
					label: provider,
				}))
			: [{ name: "_no_providers", label: "No search providers configured", disabled: true }];

	const modelValues =
		models.length > 0
			? models.map((model) => ({
					name: model,
					label: model,
				}))
			: [];

	return baseSearchRoutingFields.map((field) => {
		if (field.name === "provider") {
			return {
				...field,
				values: providerValues,
			};
		}
		if (field.name === "model") {
			return {
				...field,
				values: modelValues,
			};
		}
		return field;
	});
}