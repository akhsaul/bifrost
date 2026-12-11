import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { panelSources, panelTestId, SourcePanels } from "./sourcePanels";

describe("source panels", () => {
	it("renders a single unified panel for all, general, and proxy", () => {
		expect(panelSources("all")).toEqual(["all"]);
		expect(panelSources("general")).toEqual(["general"]);
		expect(panelSources("proxy")).toEqual(["proxy"]);
	});

	it("keeps the canonical test id across sources and suffixes proxy", () => {
		expect(panelTestId("dashboard-x", "all")).toBe("dashboard-x");
		expect(panelTestId("dashboard-x", "general")).toBe("dashboard-x");
		expect(panelTestId("dashboard-x", "proxy")).toBe("dashboard-x-proxy");
	});

	it("renders one unified section without stacked subheadings in all mode", () => {
		const html = renderToStaticMarkup(
			<SourcePanels source="all" testIdPrefix="p">
				{(s, i) => (
					<span>
						{s}-{i}
					</span>
				)}
			</SourcePanels>,
		);
		expect(html).toContain("p-all");
		expect(html).toContain("all-0");
		expect(html).not.toContain("p-general");
		expect(html).not.toContain("p-proxy");
		expect(html).not.toContain("<h2");
	});
});