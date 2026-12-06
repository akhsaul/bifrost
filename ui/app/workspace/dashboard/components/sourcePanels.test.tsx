import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { panelSources, panelTestId, SourcePanels } from "./sourcePanels";

describe("source panels", () => {
	it("shows both panels for all and one panel otherwise", () => {
		expect(panelSources("all")).toEqual(["general", "proxy"]);
		expect(panelSources("general")).toEqual(["general"]);
		expect(panelSources("proxy")).toEqual(["proxy"]);
	});

	it("keeps the general test id and suffixes the proxy one", () => {
		expect(panelTestId("dashboard-x", "general")).toBe("dashboard-x");
		expect(panelTestId("dashboard-x", "proxy")).toBe("dashboard-x-proxy");
	});

	it("renders a headed section per panel in all mode", () => {
		const html = renderToStaticMarkup(<SourcePanels source="all" testIdPrefix="p">{(s, i) => <span>{s}-{i}</span>}</SourcePanels>);
		expect(html).toContain("p-general");
		expect(html).toContain("p-proxy");
		expect(html).toContain("General LLM");
		expect(html).toContain("Proxy");
	});

	it("omits the heading when a single source is selected", () => {
		const html = renderToStaticMarkup(<SourcePanels source="proxy" testIdPrefix="p">{(s) => <span>{s}</span>}</SourcePanels>);
		expect(html).toContain("p-proxy");
		expect(html).not.toContain("<h2");
		expect(html).not.toContain("p-general");
	});
});
