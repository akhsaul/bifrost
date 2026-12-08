import "@/lib/i18n";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { LogsFilterSidebar } from "@/components/filters/logsFilterSidebar";
import { DateTimePickerWithRange } from "@/components/ui/datePickerWithRange";
import { SourcePanels } from "./components/sourcePanels";
import { getCSVSections, EMPTY_DASHBOARD_DATA } from "./utils/exportUtils";

const filterCalls = vi.hoisted(() => [] as { args: unknown; options: { skip?: boolean } | undefined }[]);

vi.mock("@/lib/store", async (importOriginal) => {
	const actual = await importOriginal<typeof import("@/lib/store")>();
	return {
		...actual,
		useGetAvailableFilterDataQuery: (args: unknown, options?: { skip?: boolean }) => (
			filterCalls.push({ args, options }),
			{
				data: {
					providers: ["google", "openai"],
					models: ["gemini-2.5-pro", "gpt-4o"],
				},
				isUninitialized: false,
				isLoading: false,
				isFetching: false,
			}
		),
		useGetProvidersQuery: () => ({ data: [{ name: "openai" }], isUninitialized: false, isLoading: false }),
		useGetAgentsQuery: () => ({ data: { agents: [] }, isLoading: false }),
	};
});

vi.mock("@/lib/store/apis/governanceApi", () => ({
	useGetModelRoutersQuery: () => ({ data: { model_routers: [] }, isLoading: false }),
}));

describe("Unified Dashboard & Filter UI (US1)", () => {
	it("forwards source and hides general-only attribution sections when source === proxy", () => {
		filterCalls.length = 0;
		const proxyHtml = renderToStaticMarkup(<LogsFilterSidebar filters={{}} onFiltersChange={() => {}} source="proxy" />);

		expect(proxyHtml).not.toContain("team-filter-toggle");
		expect(proxyHtml).not.toContain("customer-filter-toggle");
		expect(proxyHtml).not.toContain("bu-filter-toggle");
		expect(proxyHtml).not.toContain("project-filter-toggle");
		expect(proxyHtml).not.toContain("user-filter-toggle");
		expect(proxyHtml).not.toContain("topic-filter-toggle");
		expect(proxyHtml).not.toContain("agent-filter-toggle");
		expect(proxyHtml).not.toContain("type-filter-toggle");
		expect(proxyHtml).toContain("models-filter-toggle");
		expect(proxyHtml).toContain("providers-filter-toggle");

		const callSources = filterCalls.map((c) => (c.args as { source?: string })?.source);
		expect(callSources.every((s) => s === "proxy")).toBe(true);

		const allHtml = renderToStaticMarkup(<LogsFilterSidebar filters={{}} onFiltersChange={() => {}} source="all" />);
		expect(allHtml).toContain("type-filter-toggle");
	});

	it("renders a single unified panel and single CSV section list for source=all", () => {
		const html = renderToStaticMarkup(
			<SourcePanels source="all" testIdPrefix="dashboard-overview">
				{(s) => <span data-testid="unified-child">{s}</span>}
			</SourcePanels>,
		);
		expect(html).toContain('data-testid="dashboard-overview-all"');
		expect(html.match(/unified-child/g)).toHaveLength(1);

		const sections = getCSVSections(
			{
				...EMPTY_DASHBOARD_DATA,
				histogramData: {
					bucket_size_seconds: 3600,
					buckets: [{ timestamp: "2026-06-01T00:00:00Z", count: 5, success: 4, error: 1, cancelled: 0 }],
				},
			},
			"overview",
		);
		expect(sections.map((s) => s.name)).toEqual([
			"overview-volume",
			"overview-tokens",
			"overview-cost",
			"overview-model-usage",
			"overview-latency",
		]);
	});

	it("renders DateTimePickerWithRange with predefined period label", () => {
		const presetFrom = new Date(2026, 8, 10, 14, 23);
		const presetTo = new Date(2026, 8, 10, 15, 23);

		const pickerHtml = renderToStaticMarkup(
			<DateTimePickerWithRange
				dateTime={{ from: presetFrom, to: presetTo }}
				predefinedPeriod="1h"
				preDefinedPeriods={[{ label: "Last 1 hour", value: "1h" }]}
			/>,
		);
		expect(pickerHtml).toContain("Last 1 hour");
	});
});
