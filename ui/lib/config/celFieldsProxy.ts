/**
 * CEL Fields Configuration for Proxy Rules
 * Merges proxy-specific CEL variables with routing CEL variables (proxy wins on duplicates).
 */

import { baseRoutingFields, CELFieldDefinition, getRoutingFields } from "@/lib/config/celFieldsRouting";

export const baseProxyFields: CELFieldDefinition[] = [
	{
		name: "system_prompt",
		label: "System Prompt",
		placeholder: "e.g., Research subagent, Codebase Researcher",
		inputType: "text",
		valueEditorType: "text",
		operators: ["contains", "=", "!=", "beginsWith", "endsWith", "matches"],
		defaultOperator: "contains",
		description: "Antigravity system instruction content. Supports substring and regex matching.",
	},
	{
		name: "agent",
		label: "Agent Name",
		placeholder: "e.g., research, egm-codebase-details",
		inputType: "text",
		valueEditorType: (operator: string) => (operator === "in" || operator === "notIn" ? "select" : "text"),
		operators: ["=", "!=", "in", "notIn", "contains", "beginsWith", "endsWith", "matches"],
		defaultOperator: "=",
		description: "Subagent role or type name parsed from system instruction or request context.",
	},
	{
		name: "model",
		label: "Requested Model",
		placeholder: "e.g., gemini-3.8-flash-low, gpt-5-nano",
		inputType: "text",
		valueEditorType: (operator: string) => (operator === "in" || operator === "notIn" ? "select" : "text"),
		operators: ["=", "!=", "in", "notIn", "contains", "beginsWith", "endsWith", "matches"],
		defaultOperator: "=",
		description: "The model requested by the incoming Antigravity client.",
	},
	{
		name: "headers",
		label: "Header",
		placeholder: "e.g., x-agent, authorization (use lowercase header name)",
		inputType: "keyValue",
		valueEditorType: "keyValue",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "HTTP request headers (format: header_name:value).",
	},
	{
		name: "path",
		label: "Request Path",
		placeholder: "e.g., /v1internal:streamGenerateContent",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches"],
		defaultOperator: "=",
		description: "HTTP endpoint path being requested.",
	},
	{
		name: "method",
		label: "HTTP Method",
		placeholder: "Select method",
		inputType: "select",
		valueEditorType: "select",
		operators: ["=", "!="],
		defaultOperator: "=",
		values: [
			{ name: "POST", label: "POST" },
			{ name: "GET", label: "GET" },
		],
		description: "HTTP request method.",
	},
	{
		name: "body",
		label: "Request Body",
		placeholder: "e.g., model:gemini-3.8-flash or user_agent:antigravity",
		inputType: "keyValue",
		valueEditorType: "keyValue",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "Parsed JSON request body fields (format: field_key:value; bodies > 1 MiB yield empty map).",
	},
];

const proxyFieldNames = new Set(baseProxyFields.map((f) => f.name));

/**
 * Merged static field list: baseProxyFields first, followed by baseRoutingFields excluding duplicates
 * (such as "model" and "headers", where proxy definitions win).
 */
export const mergedProxyFields: CELFieldDefinition[] = [
	...baseProxyFields,
	...baseRoutingFields.filter((f) => !proxyFieldNames.has(f.name)),
];

/**
 * Get proxy fields populated with dynamic provider and model values.
 */
export function getProxyFields(providers: string[] = [], models: string[] = []): CELFieldDefinition[] {
	const modelValues =
		models.length > 0
			? models.map((model) => ({
					name: model,
					label: model,
				}))
			: [];

	const dynamicRoutingFields = getRoutingFields(providers, models).filter((f) => !proxyFieldNames.has(f.name));

	const hydratedProxyFields = baseProxyFields.map((field) => {
		if (field.name === "model" && modelValues.length > 0) {
			return {
				...field,
				values: modelValues,
			};
		}
		return field;
	});

	return [...hydratedProxyFields, ...dynamicRoutingFields];
}
