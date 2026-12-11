import { describe, expect, it } from "vitest";
import { type DashboardData, EMPTY_DASHBOARD_DATA, getCSVSectionsBySource } from "./exportUtils";

const withVolume = (count: number): DashboardData => ({
	...EMPTY_DASHBOARD_DATA,
	histogramData: {
		buckets: [{ timestamp: "2026-01-01T00:00:00Z", count, success: count, error: 0, cancelled: 0 }],
		bucket_size_seconds: 3600,
	},
	mcpHistogramData: { buckets: [], bucket_size_seconds: 3600 } as unknown as DashboardData["mcpHistogramData"],
});

const names = (sections: { name: string }[]) => sections.map((s) => s.name);

describe("getCSVSectionsBySource", () => {
	it("keeps plain section names for a single source", () => {
		const sections = getCSVSectionsBySource([{ panelSource: "general", data: withVolume(1) }], "overview", false);
		expect(names(sections)).toContain("overview-volume");
		expect(names(sections).every((n) => !n.startsWith("general-"))).toBe(true);
	});

	it("prefixes each section with its source when several are exported", () => {
		const sections = getCSVSectionsBySource(
			[
				{ panelSource: "general", data: withVolume(3) },
				{ panelSource: "proxy", data: withVolume(7) },
			],
			"overview",
			true,
		);
		const byName = Object.fromEntries(sections.map((s) => [s.name, s.csv.rows]));
		expect(byName["general-overview-volume"][0][1]).toBe(3);
		expect(byName["proxy-overview-volume"][0][1]).toBe(7);
	});

	it("exports MCP once, from the general data, without a source prefix", () => {
		const sections = getCSVSectionsBySource(
			[
				{ panelSource: "general", data: withVolume(1) },
				{ panelSource: "proxy", data: withVolume(2) },
			],
			"all",
			true,
		);
		expect(names(sections).filter((n) => n === "mcp-volume")).toHaveLength(1);
		expect(names(sections).some((n) => n.endsWith("-mcp-volume"))).toBe(false);
	});

	it("still exports MCP when only the proxy source is selected", () => {
		const sections = getCSVSectionsBySource([{ panelSource: "proxy", data: withVolume(2) }], "mcp", false);
		expect(names(sections)).toEqual(["mcp-volume", "mcp-cost", "mcp-top-tools"]);
	});

	it("returns nothing for an empty source list", () => {
		expect(getCSVSectionsBySource([], "all", false)).toEqual([]);
	});
});