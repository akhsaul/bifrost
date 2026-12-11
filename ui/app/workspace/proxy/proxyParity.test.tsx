import "@/lib/i18n";
import { TooltipProvider } from "@/components/ui/tooltip";
import { buildProxyLogQuery } from "@/lib/store/apis/proxyControlApi";
import type { ProxyLog } from "@/lib/types/proxyControl";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { ProxyFilterSidebar } from "@/components/filters/proxyFilterSidebar";
import { ProxyHeaderView } from "./views/proxyHeaderView";
import { proxyLogToLogEntry } from "./views/proxyLogDetailSheet";
import { ProxyVolumeChart } from "./views/proxyVolumeChart";

const filterDataCalls = vi.hoisted(
	() => [] as { args: unknown; options: { skip?: boolean; refetchOnMountOrArgChange?: boolean } | undefined }[],
);

vi.mock("@/lib/store", async (importOriginal) => {
	const actual = await importOriginal<typeof import("@/lib/store")>();
	return {
		...actual,
		useGetProxyLogFilterDataQuery: (args: unknown, options?: { skip?: boolean; refetchOnMountOrArgChange?: boolean }) => (
			filterDataCalls.push({ args, options }),
			{
				data: {
					target_domains: ["daily-cloudcode-pa.googleapis.com"],
					http_methods: ["POST", "CONNECT"],
					entry_channels: ["inference", "passthrough", "forward_proxy"],
					dispositions: ["routed", "passthrough", "blocked"],
					block_rules: [],
					matched_rules: [{ id: "pr-1", name: "Route Flash" }],
					providers: ["antigravity", "anthropic"],
					models: ["gemini-2.5-flash", "claude-sonnet-4-5"],
					aliases: [],
					selected_keys: [],
					virtual_keys: [],
					routing_rules: [],
					routing_engines: [],
					stop_reasons: ["STOP"],
					tool_call_names: [],
					apps: [],
					user_agents: [],
					metadata_keys: { env: ["prod"] },
				},
				isLoading: false,
				isFetching: false,
				refetch: vi.fn(),
			}
		),
		useRecalculateProxyLogCostsMutation: () => [vi.fn(), { isLoading: false }],
		useCancelProxyRecalculateCostJobMutation: () => [vi.fn(), { isLoading: false }],
		useGetProxyRecalculateCostStatusQuery: () => ({ data: { status: "idle" } }),
		useLazyGetProxyLogsQuery: () => [vi.fn(), { isFetching: false }],
		useLazyGetProxyLogStatsQuery: () => [vi.fn(), { isFetching: false }],
	};
});

describe("Antigravity Proxy Logs Dashboard Parity UI", () => {
	it("adapts a ProxyLog into a full LogEntry via proxyLogToLogEntry without dropping LLM observability", () => {
		const proxyLog: ProxyLog = {
			id: "ag-req-123",
			timestamp: "2026-12-02T10:00:00Z",
			created_at: "2026-12-02T10:00:00Z",
			proxy_scope: "antigravity",
			entry_channel: "inference",
			http_method: "POST",
			target_domain: "daily-cloudcode-pa.googleapis.com",
			endpoint_path: "/v1internal:generateContent",
			disposition: "routed",
			status: "success",
			status_code: 200,
			stream: false,
			latency: 145.2,
			bytes_in: 400,
			bytes_out: 900,
			provider: "antigravity",
			model: "gemini-2.5-flash",
			served_model: "gemini-2.5-flash",
			object_type: "responses",
			prompt_tokens: 100,
			completion_tokens: 50,
			total_tokens: 150,
			cost: 0.012,
			content_summary: "hello parity",
			content_hidden: false,
		};

		const entry = proxyLogToLogEntry(proxyLog);
		expect(entry.id).toBe("ag-req-123");
		expect(entry.provider).toBe("antigravity");
		expect(entry.model).toBe("gemini-2.5-flash");
		expect(entry.object).toBe("responses");
		expect(entry.token_usage?.prompt_tokens).toBe(100);
		expect(entry.token_usage?.completion_tokens).toBe(50);
		expect(entry.token_usage?.total_tokens).toBe(150);
		expect(entry.cost).toBe(0.012);
		expect(entry.is_passthrough).toBe(false);
	});

	it("serializes LLM parity filters, metadata, search, and sorting into buildProxyLogQuery", () => {
		const qs = buildProxyLogQuery(
			{
				proxy_scope: "antigravity",
				request_id: "ag-exact-9",
				content_search: "hello world",
				roots_only: true,
				providers: ["anthropic", "openai"],
				models: ["claude-sonnet-4-5"],
				metadata_filters: { env: ["prod"] },
			},
			{ limit: 25, offset: 0, sort_by: "cost", order: "desc" },
		);

		expect(qs).toContain("request_id=ag-exact-9");
		expect(qs).toContain("content_search=hello+world");
		expect(qs).toContain("roots_only=true");
		expect(qs).toContain("providers=anthropic%2Copenai");
		expect(qs).toContain("models=claude-sonnet-4-5");
		expect(qs).toContain("metadata_env=prod");
		expect(qs).toContain("sort_by=cost");
	});

	it("renders ProxyHeaderView with Live, Grouped, Search, Date range, and action controls", () => {
		const html = renderToStaticMarkup(
			<TooltipProvider>
				<ProxyHeaderView
					filters={{ request_id: "ag-42", entry_channels: ["inference"] }}
					onFiltersChange={() => {}}
					grouped={true}
					onGroupedToggle={() => {}}
					polling={true}
					onPollToggle={() => {}}
					loading={false}
					onRefresh={() => {}}
					columnEntries={[]}
					onToggleColumnVisibility={() => {}}
					onResetColumns={() => {}}
					totalLogs={42}
					selectedIds={["ag-1", "ag-2"]}
					onBulkDelete={() => {}}
					currentPageLogs={[]}
					period="24h"
					onPeriodChange={() => {}}
				/>
			</TooltipProvider>,
		);

		expect(html).toContain("Live");
		expect(html).toContain("Grouped");
		expect(html).toContain("ID");
		expect(html).toContain("Refresh");
	});

	it("renders ProxyFilterSidebar with both Proxy traffic facets and LLM observability facets", () => {
		const html = renderToStaticMarkup(<ProxyFilterSidebar filters={{}} onFiltersChange={() => {}} />);

		expect(html).toContain("Status");
		expect(html).toContain("Channel");
		expect(html).toContain("Disposition");
		expect(html).toContain("Provider");
		expect(html).toContain("Model");
		expect(html).toContain("Token");
		expect(html).toContain("Cost");
		expect(html).toContain("Latency");
	});

	it("does not fetch any filter data until a filter section is opened", () => {
		filterDataCalls.length = 0;
		renderToStaticMarkup(<ProxyFilterSidebar filters={{}} onFiltersChange={() => {}} />);

		expect(filterDataCalls.length).toBeGreaterThan(0);
		expect(filterDataCalls.every((c) => c.options?.skip === true)).toBe(true);
	});

	it("fetches only the dimension of a section that has an active filter with refetchOnMountOrArgChange", () => {
		filterDataCalls.length = 0;
		renderToStaticMarkup(<ProxyFilterSidebar filters={{ models: ["gemini-2.5-flash"] }} onFiltersChange={() => {}} />);

		const active = filterDataCalls.filter((c) => c.options?.skip !== true);
		expect(active.map((c) => c.args)).toEqual([{ dimensions: ["models"] }]);
		expect(active[0]?.options?.refetchOnMountOrArgChange).toBe(true);
	});

	it("renders metadata section with a single metadata_keys query and global search input", () => {
		filterDataCalls.length = 0;
		const html = renderToStaticMarkup(<ProxyFilterSidebar filters={{ metadata_filters: { env: ["prod"] } }} onFiltersChange={() => {}} />);

		const metaCalls = filterDataCalls.filter((c) => (c.args as { dimensions?: string[] })?.dimensions?.includes("metadata_keys"));
		expect(metaCalls).toHaveLength(1);
		expect(metaCalls[0]?.options?.skip).toBe(false);
		expect(html).toContain('data-testid="proxy-metadata-search-input"');
		expect(html).toContain('data-testid="proxy-meta-env-custom-input"');
	});

	it("renders ProxyVolumeChart collapsible header and volume/cost/latency controls", () => {
		const html = renderToStaticMarkup(
			<ProxyVolumeChart
				histogram={{ buckets: [], bucket_size_seconds: 300 }}
				costHistogram={{ buckets: [], bucket_size_seconds: 300, models: [] }}
				latencyHistogram={{ buckets: [], bucket_size_seconds: 300 }}
				loading={false}
				startTime={1700000000}
				endTime={1700003600}
				period="24h"
				onTimeRangeChange={() => {}}
				isOpen={true}
				onOpenChange={() => {}}
			/>,
		);

		expect(html).toContain("proxy-chart-mode-volume");
		expect(html).toContain("proxy-chart-mode-cost");
		expect(html).toContain("proxy-chart-mode-latency");
		expect(html).toContain("Request Volume");
	});
});