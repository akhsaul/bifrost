/**
 * CEL Fields & Converter Configuration for Search Routing Rules
 * Matches backend core/search/cel.go canonical variable environment 1:1.
 */

import { CELFieldDefinition } from "@/lib/config/celFieldsRouting";
import { getOperatorCELSyntax } from "@/lib/config/celOperatorsRouting";
import { RuleGroupType, RuleType } from "react-querybuilder";

export interface SearchCELVariableDoc {
	name: string;
	type: string;
	category: "Request & Model" | "Search Context" | "Governance & Usage";
	description: string;
	example: string;
}

export const SEARCH_CEL_VARIABLES_REFERENCE: SearchCELVariableDoc[] = [
	// Request & Model
	{
		name: "model",
		type: "string",
		category: "Request & Model",
		description: "Requested model name (normalized from provider/model).",
		example: `model == "gemini-3.5-flash-lite"`,
	},
	{
		name: "provider",
		type: "string",
		category: "Request & Model",
		description: "Requested provider name (e.g. antigravity, openai, gemini).",
		example: `provider == "antigravity"`,
	},
	{
		name: "headers",
		type: "map<string, string>",
		category: "Request & Model",
		description: "Lowercased HTTP request headers.",
		example: `"x-env" in headers && headers["x-env"] == "prod"`,
	},
	{
		name: "query_params",
		type: "map<string, string>",
		category: "Request & Model",
		description: "URL query parameters (alias: params).",
		example: `"tier" in query_params && query_params["tier"] == "pro"`,
	},
	{
		name: "request.path",
		type: "string",
		category: "Request & Model",
		description: "HTTP request path.",
		example: `request.path.startsWith("/v1/")`,
	},
	{
		name: "request.method",
		type: "string",
		category: "Request & Model",
		description: "HTTP method (e.g. POST).",
		example: `request.method == "POST"`,
	},
	{
		name: "request.type",
		type: "string",
		category: "Request & Model",
		description: "Request surface: chat, responses, search, or proxy.",
		example: `request.type in ["chat", "responses"]`,
	},
	{
		name: "request.stream",
		type: "bool",
		category: "Request & Model",
		description: "Whether the client requested streaming.",
		example: `request.stream == true`,
	},
	{
		name: "request.has_other_tools",
		type: "bool",
		category: "Request & Model",
		description: "True when non-search tools (e.g. read_file, bash) are present.",
		example: `!request.has_other_tools`,
	},
	{
		name: "reasoning_effort",
		type: "string",
		category: "Request & Model",
		description: "Requested reasoning effort (low, medium, high, etc.).",
		example: `reasoning_effort == "high"`,
	},
	// Search Context
	{
		name: "search_query",
		type: "string",
		category: "Search Context",
		description: "Extracted web search query text (alias: query).",
		example: `search_query.lowerAscii().contains("pricing")`,
	},
	{
		name: "search_depth",
		type: "string",
		category: "Search Context",
		description: "Requested search depth (basic or advanced).",
		example: `search_depth == "advanced"`,
	},
	{
		name: "topic",
		type: "string",
		category: "Search Context",
		description: "Search topic category (general or news).",
		example: `topic == "news"`,
	},
	{
		name: "time_range",
		type: "string",
		category: "Search Context",
		description: "Recency filter (day, week, month, year).",
		example: `time_range in ["day", "week"]`,
	},
	{
		name: "country",
		type: "string",
		category: "Search Context",
		description: "ISO country code for localized search.",
		example: `country == "US"`,
	},
	// Governance & Usage
	{
		name: "budget_used",
		type: "double",
		category: "Governance & Usage",
		description: "Active governance budget usage percentage (0-100).",
		example: `budget_used > 80.0`,
	},
	{
		name: "tokens_used",
		type: "double",
		category: "Governance & Usage",
		description: "Active governance token rate-limit usage percentage (0-100).",
		example: `tokens_used < 90.0`,
	},
	{
		name: "virtual_key_id",
		type: "string",
		category: "Governance & Usage",
		description: "Governance virtual key ID.",
		example: `virtual_key_id == "vk_123"`,
	},
	{
		name: "virtual_key_name",
		type: "string",
		category: "Governance & Usage",
		description: "Governance virtual key display name.",
		example: `virtual_key_name == "prod-agent"`,
	},
	{
		name: "team_id",
		type: "string",
		category: "Governance & Usage",
		description: "Governance team ID.",
		example: `team_id == "team_eng"`,
	},
	{
		name: "team_name",
		type: "string",
		category: "Governance & Usage",
		description: "Governance team name.",
		example: `team_name == "research"`,
	},
	{
		name: "customer_id",
		type: "string",
		category: "Governance & Usage",
		description: "Governance customer ID.",
		example: `customer_id == "cust_acme"`,
	},
	{
		name: "customer_name",
		type: "string",
		category: "Governance & Usage",
		description: "Governance customer name.",
		example: `customer_name == "Acme Corp"`,
	},
	{
		name: "user_id",
		type: "string",
		category: "Governance & Usage",
		description: "Authenticated user ID.",
		example: `user_id != ""`,
	},
];

export const baseSearchRoutingFields: CELFieldDefinition[] = [
	{
		name: "model",
		label: "Model",
		placeholder: "e.g., gemini-3.5-flash-lite",
		inputType: "text",
		valueEditorType: (operator: string) =>
			operator === "=" || operator === "!=" || operator === "in" || operator === "notIn" ? "select" : "text",
		operators: ["=", "!=", "in", "notIn", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "Requested model name (normalized from provider/model).",
	},
	{
		name: "provider",
		label: "Provider",
		placeholder: "Select or type provider",
		inputType: "select",
		valueEditorType: (operator: string) => (operator === "matches" ? "text" : "select"),
		operators: ["=", "!=", "in", "notIn", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "Requested provider (e.g., antigravity, openai, gemini, exa).",
	},
	{
		name: "search_query",
		label: "Search Query",
		placeholder: "e.g., latest AI news",
		inputType: "text",
		valueEditorType: "text",
		operators: ["contains", "=", "!=", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "contains",
		description: "Extracted web search query text.",
	},
	{
		name: "topic",
		label: "Topic",
		placeholder: "Select topic",
		inputType: "select",
		valueEditorType: (operator: string) => (operator === "matches" ? "text" : "select"),
		operators: ["=", "!=", "in", "notIn", "matches", "null", "notNull"],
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
		operators: ["=", "!=", "in", "notIn", "matches", "null", "notNull"],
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
		description: "Recency filter (day, week, month, year).",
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
		name: "reasoning_effort",
		label: "Reasoning Effort",
		placeholder: "Select effort",
		inputType: "select",
		valueEditorType: (operator: string) => (operator === "matches" ? "text" : "select"),
		operators: ["=", "!=", "in", "notIn", "null", "notNull"],
		defaultOperator: "=",
		values: [
			{ name: "none", label: "none" },
			{ name: "minimal", label: "minimal" },
			{ name: "low", label: "low" },
			{ name: "medium", label: "medium" },
			{ name: "high", label: "high" },
			{ name: "xhigh", label: "xhigh" },
		],
		description: "Requested reasoning effort level.",
	},
	{
		name: "request.type",
		label: "Request Type",
		placeholder: "Select request type",
		inputType: "select",
		valueEditorType: "select",
		operators: ["=", "!=", "in", "notIn"],
		defaultOperator: "=",
		values: [
			{ name: "chat", label: "Chat Completions" },
			{ name: "responses", label: "Responses API" },
			{ name: "proxy", label: "Proxy" },
			{ name: "search", label: "Direct /v1/search" },
		],
		description: "Gateway surface where the request arrived.",
	},
	{
		name: "request.path",
		label: "Request Path",
		placeholder: "e.g., /v1/chat/completions",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches"],
		defaultOperator: "beginsWith",
		description: "HTTP request path.",
	},
	{
		name: "request.method",
		label: "Request Method",
		placeholder: "POST",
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
		name: "request.stream",
		label: "Request Stream",
		placeholder: "Select boolean",
		inputType: "select",
		valueEditorType: "select",
		operators: ["=", "!="],
		defaultOperator: "=",
		values: [
			{ name: "true", label: "true (streaming)" },
			{ name: "false", label: "false (non-streaming)" },
		],
		description: "Whether streaming was requested.",
	},
	{
		name: "request.has_other_tools",
		label: "Has Other Tools",
		placeholder: "Select boolean",
		inputType: "select",
		valueEditorType: "select",
		operators: ["=", "!="],
		defaultOperator: "=",
		values: [
			{ name: "false", label: "false (pure web search)" },
			{ name: "true", label: "true (multi-tool session)" },
		],
		description: "True when non-search tools (e.g. read_file, bash) are present.",
	},
	{
		name: "budget_used",
		label: "Budget Used (%)",
		placeholder: "e.g., 80",
		inputType: "number",
		valueEditorType: "number",
		operators: [">", ">=", "<", "<=", "=", "!="],
		defaultOperator: ">",
		description: "Active governance budget usage percentage (0–100).",
	},
	{
		name: "tokens_used",
		label: "Tokens Used (%)",
		placeholder: "e.g., 80",
		inputType: "number",
		valueEditorType: "number",
		operators: [">", ">=", "<", "<=", "=", "!="],
		defaultOperator: ">",
		description: "Active governance token rate-limit usage percentage (0–100).",
	},
	{
		name: "headers",
		label: "Headers",
		placeholder: "e.g., x-env:prod",
		inputType: "keyValue",
		valueEditorType: "keyValue",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "Lowercased HTTP headers (key:value, or key alone for null/notNull).",
	},
	{
		name: "query_params",
		label: "Query Params",
		placeholder: "e.g., tier:pro",
		inputType: "keyValue",
		valueEditorType: "keyValue",
		operators: ["=", "!=", "contains", "beginsWith", "endsWith", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "URL query parameters (key:value, or key alone for null/notNull).",
	},
	{
		name: "virtual_key_id",
		label: "Virtual Key ID",
		placeholder: "e.g., vk_...",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "in", "notIn", "null", "notNull"],
		defaultOperator: "=",
		description: "Governance virtual key ID.",
	},
	{
		name: "virtual_key_name",
		label: "Virtual Key Name",
		placeholder: "e.g., prod-key",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "in", "notIn", "contains", "matches", "null", "notNull"],
		defaultOperator: "=",
		description: "Governance virtual key name.",
	},
	{
		name: "team_id",
		label: "Team ID",
		placeholder: "e.g., team_...",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "in", "notIn", "null", "notNull"],
		defaultOperator: "=",
		description: "Governance team ID.",
	},
	{
		name: "team_name",
		label: "Team Name",
		placeholder: "e.g., engineering",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "in", "notIn", "contains", "null", "notNull"],
		defaultOperator: "=",
		description: "Governance team name.",
	},
	{
		name: "customer_id",
		label: "Customer ID",
		placeholder: "e.g., cust_...",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "in", "notIn", "null", "notNull"],
		defaultOperator: "=",
		description: "Governance customer ID.",
	},
	{
		name: "customer_name",
		label: "Customer Name",
		placeholder: "e.g., acme",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "in", "notIn", "contains", "null", "notNull"],
		defaultOperator: "=",
		description: "Governance customer name.",
	},
	{
		name: "user_id",
		label: "User ID",
		placeholder: "e.g., user_123",
		inputType: "text",
		valueEditorType: "text",
		operators: ["=", "!=", "in", "notIn", "null", "notNull"],
		defaultOperator: "=",
		description: "Authenticated user ID.",
	},
];

/**
 * Get search routing fields populated with dynamic providers and models.
 */
export function getSearchRoutingFields(providers: string[] = [], models: string[] = []): CELFieldDefinition[] {
	const providerValues =
		providers.length > 0
			? providers.map((provider) => ({
					name: provider,
					label: provider,
				}))
			: [{ name: "_no_providers", label: "No providers configured", disabled: true }];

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

function escapeCELString(value: string): string {
	return value.replace(/\\/g, "\\\\").replace(/"/g, '\\"').replace(/\n/g, "\\n").replace(/\r/g, "\\r");
}

function parseKeyValuePair(value: string): { key: string; value: string } | null {
	if (!value || typeof value !== "string" || value.startsWith("[")) {
		return null;
	}
	const colonIndex = value.indexOf(":");
	if (colonIndex > 0) {
		return {
			key: value.substring(0, colonIndex).trim(),
			value: value.substring(colonIndex + 1).trim(),
		};
	}
	return {
		key: value.trim(),
		value: "",
	};
}

function formatStringOrList(value: unknown, operator: string): string {
	if (operator === "in" || operator === "notIn") {
		let arrayValue: string[];
		if (typeof value === "string") {
			try {
				const parsed = JSON.parse(value);
				arrayValue = Array.isArray(parsed) ? parsed.map(String) : [value];
			} catch {
				arrayValue = value
					.split(",")
					.map((v) => v.trim())
					.filter(Boolean);
			}
		} else if (Array.isArray(value)) {
			arrayValue = value.map(String);
		} else {
			arrayValue = [String(value ?? "")];
		}
		return `[${arrayValue.map((v) => `"${escapeCELString(v)}"`).join(", ")}]`;
	}
	return `"${escapeCELString(String(value ?? ""))}"`;
}

function convertSearchRuleToCEL(rule: RuleType): string {
	const { field, operator, value } = rule;
	if (!field || !operator) {
		return "";
	}
	const celOperator = getOperatorCELSyntax(operator);
	const isKeyValueField = field === "headers" || field === "query_params" || field === "params";

	if (operator === "null") {
		if (isKeyValueField) {
			const kv = parseKeyValuePair(String(value ?? ""));
			if (kv?.key) {
				return `!("${escapeCELString(kv.key)}" in ${field})`;
			}
		}
		return `${field} == ""`;
	}

	if (operator === "notNull") {
		if (isKeyValueField) {
			const kv = parseKeyValuePair(String(value ?? ""));
			if (kv?.key) {
				return `"${escapeCELString(kv.key)}" in ${field}`;
			}
		}
		return `${field} != ""`;
	}

	if (field === "request.stream" || field === "request.has_other_tools") {
		const boolVal = String(value) === "true" ? "true" : "false";
		return `${field} ${celOperator} ${boolVal}`;
	}

	if (field === "budget_used" || field === "tokens_used") {
		const raw = String(value ?? "").trim();
		const num = Number.parseFloat(raw);
		const formatted = Number.isNaN(num) ? raw || "0.0" : Number.isInteger(num) ? `${num}.0` : String(num);
		return `${field} ${celOperator} ${formatted}`;
	}

	const stringMethods = ["startsWith", "endsWith", "contains", "matches"];
	if (stringMethods.includes(celOperator)) {
		if (isKeyValueField) {
			const kv = parseKeyValuePair(String(value ?? ""));
			if (kv?.key && kv.value) {
				const k = `"${escapeCELString(kv.key)}"`;
				const v = `"${escapeCELString(kv.value)}"`;
				return `(${k} in ${field} && ${field}[${k}].${celOperator}(${v}))`;
			}
			return "";
		}
		return `${field}.${celOperator}(${formatStringOrList(value, operator)})`;
	}

	if (isKeyValueField) {
		const kv = parseKeyValuePair(String(value ?? ""));
		if (kv?.key && kv.value) {
			const k = `"${escapeCELString(kv.key)}"`;
			const fieldPath = `${field}[${k}]`;
			const actualValue = formatStringOrList(kv.value, operator);
			if (operator === "notIn") {
				return `!(${k} in ${field} && ${fieldPath} in ${actualValue})`;
			}
			return `(${k} in ${field} && ${fieldPath} ${celOperator} ${actualValue})`;
		}
		return "";
	}

	const formattedValue = formatStringOrList(value, operator);
	if (operator === "notIn") {
		return `!(${field} in ${formattedValue})`;
	}
	return `${field} ${celOperator} ${formattedValue}`;
}

/**
 * Convert a Search Routing Rule query group into a cel-go compatible expression.
 */
export function convertSearchRuleGroupToCEL(ruleGroup: RuleGroupType | undefined): string {
	if (!ruleGroup || !ruleGroup.rules || ruleGroup.rules.length === 0) {
		return "";
	}
	const combinator = ruleGroup.combinator === "or" ? "||" : "&&";
	const expressions: string[] = [];
	for (const rule of ruleGroup.rules) {
		if ("rules" in rule) {
			const nested = convertSearchRuleGroupToCEL(rule as RuleGroupType);
			if (nested) {
				expressions.push(`(${nested})`);
			}
		} else {
			const single = convertSearchRuleToCEL(rule as RuleType);
			if (single) {
				expressions.push(single);
			}
		}
	}
	if (expressions.length === 0) return "";
	if (expressions.length === 1) return expressions[0];
	return expressions.join(` ${combinator} `);
}
