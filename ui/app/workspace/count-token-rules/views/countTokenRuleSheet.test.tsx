import type { ModelProvider } from "@/lib/types/config";
import type { CountTokenRule } from "@/lib/types/countTokenRules";
import type React from "react";
import { renderToReadableStream } from "react-dom/server";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { CountTokenRuleSheet } from "./countTokenRuleSheet";

let mockProviders: ModelProvider[] = [];

vi.mock("@/lib/store", () => ({
	getErrorMessage: (err: unknown) => String(err),
}));

vi.mock("@/lib/store/apis/providersApi", () => ({
	useGetProvidersQuery: () => ({ data: mockProviders, isLoading: false }),
	useGetAllKeysQuery: () => ({ data: [] }),
}));

vi.mock("@/lib/store/apis/countTokenRulesApi", () => ({
	useCreateCountTokenRuleMutation: () => [vi.fn(), { isLoading: false }],
	useUpdateCountTokenRuleMutation: () => [vi.fn(), { isLoading: false }],
}));

vi.mock("@enterprise/lib", () => ({
	RbacResource: { RoutingRules: "routing_rules" },
	RbacOperation: { Create: "create", Update: "update" },
	useRbac: () => true,
}));

vi.mock("@/components/ui/sheet", () => ({
	Sheet: ({ open, children }: { open?: boolean; children?: React.ReactNode }) => (open ? <div>{children}</div> : null),
	SheetContent: ({ children }: { children?: React.ReactNode }) => <div>{children}</div>,
	SheetHeader: ({ children }: { children?: React.ReactNode }) => <div>{children}</div>,
	SheetTitle: ({ children }: { children?: React.ReactNode }) => <h2>{children}</h2>,
	SheetDescription: ({ children }: { children?: React.ReactNode }) => <p>{children}</p>,
}));

vi.mock("@/components/ui/providerSelector", () => ({
	ProviderSelector: ({
		value,
		filter,
		extraOptions = [],
		emptyMessage,
	}: {
		value: string;
		filter?: (provider: ModelProvider) => boolean;
		extraOptions?: Array<{ value: string; label: string }>;
		emptyMessage?: string;
	}) => {
		const filtered = filter ? mockProviders.filter(filter) : mockProviders;
		const configuredMatch = mockProviders.find((p) => p.name === value);
		const isPinned = Boolean(value && configuredMatch && !filtered.some((p) => p.name === value));
		return (
			<div
				data-testid="mock-target-provider-selector"
				data-value={value}
				data-options={filtered.map((p) => p.name).join(",")}
				data-pinned={isPinned ? value : ""}
				data-extra-options={extraOptions.map((o) => o.value).join(",")}
				data-empty-message={filtered.length === 0 ? emptyMessage : ""}
			/>
		);
	},
}));

vi.mock("@/components/ui/modelSelector", () => ({
	ModelSelector: () => <div data-testid="mock-model-selector" />,
}));

vi.mock("@/app/workspace/count-token-rules/components/celBuilder/celRuleBuilder", () => ({
	CELRuleBuilder: ({ providers = [] }: { providers?: string[] }) => (
		<div data-testid="mock-cel-rule-builder" data-providers={providers.join(",")} />
	),
}));

const makeProvider = (name: string, custom_provider_config?: ModelProvider["custom_provider_config"]): ModelProvider => ({
	name: name as ModelProvider["name"],
	provider_status: "active",
	network_config: {
		default_request_timeout_in_seconds: 300,
		max_retries: 0,
		retry_backoff_initial: 500,
		retry_backoff_max: 5000,
	},
	concurrency_and_buffer_size: {
		concurrency: 1000,
		buffer_size: 5000,
	},
	custom_provider_config,
});

async function renderSheet(editingRule?: CountTokenRule | null): Promise<string> {
	const stream = await renderToReadableStream(
		<CountTokenRuleSheet open={true} onOpenChange={() => {}} editingRule={editingRule} />,
	);
	await stream.allReady;
	return await new Response(stream).text();
}

describe("CountTokenRuleSheet", () => {
	beforeEach(() => {
		mockProviders = [];
	});

	it("filters Target Provider to count-tokens-capable built-in and custom providers while leaving CEL providers unfiltered", async () => {
		mockProviders = [
			makeProvider("openai"),
			makeProvider("anthropic"),
			makeProvider("gemini"),
			makeProvider("antigravity"),
			makeProvider("groq"),
			makeProvider("custom-openai-default", { base_provider_type: "openai" }),
			makeProvider("custom-bedrock-enabled", {
				base_provider_type: "bedrock",
				allowed_requests: { count_tokens: true } as NonNullable<ModelProvider["custom_provider_config"]>["allowed_requests"],
			}),
			makeProvider("custom-openai-disabled", {
				base_provider_type: "openai",
				allowed_requests: { chat_completion: true, count_tokens: false } as NonNullable<
					ModelProvider["custom_provider_config"]
				>["allowed_requests"],
			}),
			makeProvider("custom-antigravity", { base_provider_type: "antigravity" }),
		];

		const html = await renderSheet();

		expect(html).toContain('data-options="openai,anthropic,gemini,custom-openai-default,custom-bedrock-enabled"');
		expect(html).toContain(
			'data-providers="openai,anthropic,gemini,antigravity,groq,custom-openai-default,custom-bedrock-enabled,custom-openai-disabled,custom-antigravity"',
		);
		expect(html).not.toContain('data-testid="count-token-target-provider-warning"');
	});

	it("shows emptyMessage when no configured providers support count_tokens", async () => {
		mockProviders = [
			makeProvider("antigravity"),
			makeProvider("groq"),
			makeProvider("custom-fireworks", { base_provider_type: "fireworks" }),
		];

		const html = await renderSheet();

		expect(html).toContain('data-options=""');
		expect(html).toContain('data-empty-message="No configured providers support count_tokens"');
		expect(html).toContain('data-providers="antigravity,groq,custom-fireworks"');
	});

	it("keeps legacy unsupported configured target_provider visible and displays an inline warning on edit", async () => {
		mockProviders = [makeProvider("openai"), makeProvider("antigravity")];

		const legacyRule: CountTokenRule = {
			id: "rule-1",
			name: "Legacy Antigravity Rule",
			description: "",
			enabled: true,
			priority: 0,
			cel_expression: 'provider == "antigravity"',
			target_provider: "antigravity",
			created_at: "2026-11-28T00:00:00Z",
			updated_at: "2026-11-28T00:00:00Z",
		};

		const html = await renderSheet(legacyRule);

		expect(html).toContain('data-value="antigravity"');
		expect(html).toContain('data-pinned="antigravity"');
		expect(html).toContain('data-options="openai"');
		expect(html).toContain('data-testid="count-token-target-provider-warning"');
		expect(html).toContain("count_tokens");
	});

	it("keeps deleted unsupported target_provider in extraOptions and shows inline warning on edit", async () => {
		mockProviders = [makeProvider("openai")];

		const deletedProviderRule: CountTokenRule = {
			id: "rule-2",
			name: "Deleted Custom Rule",
			description: "",
			enabled: true,
			priority: 0,
			cel_expression: "true",
			target_provider: "deleted-custom-provider",
			created_at: "2026-11-28T00:00:00Z",
			updated_at: "2026-11-28T00:00:00Z",
		};

		const html = await renderSheet(deletedProviderRule);

		expect(html).toContain('data-value="deleted-custom-provider"');
		expect(html).toContain('data-extra-options="deleted-custom-provider"');
		expect(html).toContain('data-testid="count-token-target-provider-warning"');
	});
});
