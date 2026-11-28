/**
 * CEL Fields Configuration for Count Token Rules
 * Strictly limits available CEL variables to model, provider, and headers.
 */

import { CELFieldDefinition } from "@/lib/config/celFieldsRouting";
import { getProviderLabel } from "@/lib/constants/logs";

export const baseCountTokenFields: CELFieldDefinition[] = [
	{
		name: "model",
		label: "Model",
		placeholder: "e.g., supermemory-fast, gpt-4o",
		inputType: "text",
		valueEditorType: (operator: string) =>
			operator === "=" || operator === "!=" || operator === "in" || operator === "notIn" ? "select" : "text",
		operators: ["=", "!=", "in", "notIn", "contains", "beginsWith", "endsWith", "matches"],
		defaultOperator: "=",
		description:
			"Original model name or custom alias sent by the client in POST /v1/count_tokens (and Turn-1 total_tokens routing lookups before target rewrites).",
	},
	{
		name: "provider",
		label: "Provider",
		placeholder: "Select provider...",
		inputType: "select",
		valueEditorType: (operator: string) =>
			operator === "matches" ? "text" : operator === "in" || operator === "notIn" ? "select" : "select",
		operators: ["=", "!=", "in", "notIn", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "Inferred or explicitly prefixed provider (empty when an unmapped custom alias is sent).",
	},
	{
		name: "headers",
		label: "Header",
		placeholder: "e.g., x-client:gomemory",
		inputType: "keyValue",
		valueEditorType: "keyValue",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "HTTP request headers (format: header_name:value; matched case-insensitively).",
	},
];

/**
 * Get Count Token CEL fields populated with dynamic provider and model options.
 */
export function getCountTokenFields(providers: string[] = [], models: string[] = []): CELFieldDefinition[] {
	const providerValues =
		providers.length > 0
			? providers.map((provider) => ({
					name: provider,
					label: getProviderLabel(provider),
				}))
			: [{ name: "_no_providers", label: "No providers configured", disabled: true }];

	const modelValues =
		models.length > 0
			? models.map((model) => ({
					name: model,
					label: model,
				}))
			: [];

	return baseCountTokenFields.map((field) => {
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