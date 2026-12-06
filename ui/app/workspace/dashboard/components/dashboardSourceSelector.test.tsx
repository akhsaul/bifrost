import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { DashboardSourceSelector, dashboardSourceLabel, toDashboardSource } from "./dashboardSourceSelector";

describe("dashboard source selector", () => {
	it("falls back to all for unknown values", () => {
		expect(toDashboardSource("proxy")).toBe("proxy");
		expect(toDashboardSource("general")).toBe("general");
		expect(toDashboardSource("all")).toBe("all");
		expect(toDashboardSource("")).toBe("all");
		expect(toDashboardSource("bogus")).toBe("all");
	});

	it("renders the three source options", () => {
		const html = renderToStaticMarkup(<DashboardSourceSelector value="all" onChange={() => {}} />);
		for (const id of ["all", "general", "proxy"]) {
			expect(html).toContain(`dashboard-source-${id}`);
		}
	});

	it("labels the per-source panels", () => {
		expect(dashboardSourceLabel("general")).toBe("General LLM");
		expect(dashboardSourceLabel("proxy")).toBe("Proxy");
	});
});
