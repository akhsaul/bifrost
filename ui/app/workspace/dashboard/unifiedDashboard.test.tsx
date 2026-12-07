import "@/lib/i18n";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { LogsFilterSidebar } from "@/components/filters/logsFilterSidebar";
import { computeRangeSelection, DateTimePickerWithRange } from "@/components/ui/datePickerWithRange";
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

	it("supports multi-month custom range selection and resets preset time to 00:00-23:59", () => {
		const combineDateTime = (d: Date | undefined, t: { hour: number; minute: number } | undefined | null) =>
			d && t ? new Date(d.getFullYear(), d.getMonth(), d.getDate(), t.hour, t.minute, 0, 0) : undefined;

		const presetFrom = new Date(2026, 8, 10, 14, 23); // Sept 10, 14:23
		const presetTo = new Date(2026, 8, 10, 15, 23); // Sept 10, 15:23
		const initialTime = { from: { hour: 14, minute: 23 }, to: { hour: 15, minute: 23 } };

		// Step 1: First click on Sept 12 while in a preset period — even if DayPicker merges
		// with the preset's `to` date (`{ from: sept12, to: presetTo }`), it must stay local
		// (`{ from: sept12, to: undefined }`, no commitRange) and reset time to 00:00-23:59.
		const sept12 = new Date(2026, 8, 12);
		const firstClick = computeRangeSelection({
			range: { from: sept12, to: presetTo },
			selectedDay: sept12,
			currentDate: { from: presetFrom, to: presetTo },
			currentTime: initialTime,
			predefinedPeriod: "1h",
			committedDateTime: { from: presetFrom, to: presetTo },
			combineDateTime,
		});
		expect(firstClick.commitRange).toBeUndefined();
		expect(firstClick.clearPredefinedPeriod).toBe(true);
		expect(firstClick.nextDate).toEqual({ from: sept12, to: undefined });
		expect(firstClick.nextTime).toEqual({ from: { hour: 0, minute: 0 }, to: { hour: 23, minute: 59 } });

		// Step 2: User navigates across months to Dec 15 and clicks to complete multi-month range.
		const dec15 = new Date(2026, 11, 15);
		const secondClick = computeRangeSelection({
			range: { from: sept12, to: dec15 },
			selectedDay: dec15,
			currentDate: firstClick.nextDate,
			currentTime: firstClick.nextTime!,
			predefinedPeriod: undefined,
			committedDateTime: { from: presetFrom, to: presetTo },
			combineDateTime,
		});
		expect(secondClick.commitRange?.from?.getMonth()).toBe(8);
		expect(secondClick.commitRange?.from?.getDate()).toBe(12);
		expect(secondClick.commitRange?.from?.getHours()).toBe(0);
		expect(secondClick.commitRange?.from?.getMinutes()).toBe(0);
		expect(secondClick.commitRange?.to?.getMonth()).toBe(11);
		expect(secondClick.commitRange?.to?.getDate()).toBe(15);
		expect(secondClick.commitRange?.to?.getHours()).toBe(23);
		expect(secondClick.commitRange?.to?.getMinutes()).toBe(59);

		// Step 3: Clicking the same day a second time (`range === undefined` from DayPicker) commits [day, day].
		const sameDaySecondClick = computeRangeSelection({
			range: undefined,
			selectedDay: sept12,
			currentDate: { from: sept12, to: undefined },
			currentTime: firstClick.nextTime!,
			predefinedPeriod: undefined,
			committedDateTime: { from: presetFrom, to: presetTo },
			combineDateTime,
		});
		expect(sameDaySecondClick.commitRange?.from?.getDate()).toBe(12);
		expect(sameDaySecondClick.commitRange?.to?.getDate()).toBe(12);
		expect(sameDaySecondClick.commitRange?.from?.getHours()).toBe(0);
		expect(sameDaySecondClick.commitRange?.to?.getMinutes()).toBe(59);

		// Render sanity check via SSR.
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
