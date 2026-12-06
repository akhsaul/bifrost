import "@/lib/i18n";
import { TooltipProvider } from "@/components/ui/tooltip";
import type { ProxyLog } from "@/lib/types/proxyControl";
import { useQueryStates } from "nuqs";
import { NuqsTestingAdapter } from "nuqs/adapters/testing";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { DEFAULT_PROXY_PAGE_SIZE, DEFAULT_PROXY_PERIOD, proxyUrlStateParsers } from "./proxyUrlState";
import { ProxyTrafficTable } from "./views/proxyTrafficTable";

vi.mock("@/lib/store", async (importOriginal) => ({
	...(await importOriginal<typeof import("@/lib/store")>()),
	useGetProxyLogQuery: () => ({ data: undefined, isLoading: false }),
	useGetProxyLogTraceQuery: () => ({ data: undefined }),
}));

function UrlStateProbe({ pageSizePref }: { pageSizePref?: number }) {
	const [state] = useQueryStates(proxyUrlStateParsers(pageSizePref));
	return <pre data-testid="state">{JSON.stringify(state)}</pre>;
}

const readState = (searchParams: string, pageSizePref?: number) => {
	const html = renderToStaticMarkup(
		<NuqsTestingAdapter searchParams={searchParams}>
			<UrlStateProbe pageSizePref={pageSizePref} />
		</NuqsTestingAdapter>,
	);
	const json = html.replace(/<[^>]+>/g, "").replace(/&quot;/g, '"');
	return JSON.parse(json) as ReturnType<typeof Object>;
};

const proxyLog = (overrides: Partial<ProxyLog> = {}): ProxyLog =>
	({
		id: "log-1",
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
		bytes_in: 1,
		bytes_out: 2,
		content_hidden: false,
		...overrides,
	}) as ProxyLog;

describe("Proxy Logs URL state", () => {
	it("defaults to 10 rows, the 1h period and no open log", () => {
		const state = readState("") as Record<string, unknown>;
		expect(state.limit).toBe(DEFAULT_PROXY_PAGE_SIZE);
		expect(DEFAULT_PROXY_PAGE_SIZE).toBe(10);
		expect(state.period).toBe(DEFAULT_PROXY_PERIOD);
		expect(DEFAULT_PROXY_PERIOD).toBe("1h");
		expect(state.selected_log).toBe("");
		expect(state.polling).toBe(true);
	});

	it("opens the log named by selected_log and keeps the other values from the URL", () => {
		const state = readState("?limit=50&period=30d&polling=false&selected_log=abc-123") as Record<string, unknown>;
		expect(state.selected_log).toBe("abc-123");
		expect(state.limit).toBe(50);
		expect(state.period).toBe("30d");
		expect(state.polling).toBe(false);
	});

	it("uses the stored page-size preference only when the URL has no limit", () => {
		expect((readState("", 50) as Record<string, unknown>).limit).toBe(50);
		expect((readState("?limit=100", 50) as Record<string, unknown>).limit).toBe(100);
	});
});

describe("Proxy traffic table key column", () => {
	const render = (log: ProxyLog) =>
		renderToStaticMarkup(
			<TooltipProvider>
				<ProxyTrafficTable
					logs={[log]}
					totalItems={1}
					pagination={{ limit: 10, offset: 0, sort_by: "timestamp", order: "desc" }}
					onPaginationChange={() => {}}
					onSelectLog={() => {}}
				/>
			</TooltipProvider>,
		);

	it("shows the selected key name", () => {
		expect(render(proxyLog({ selected_key_id: "key-1", selected_key_name: "Team Gemini Key" }))).toContain("Team Gemini Key");
	});

	it("falls back to the key id when there is no name", () => {
		expect(render(proxyLog({ selected_key_id: "key-only-id" }))).toContain("key-only-id");
	});

	it("has a Key column header", () => {
		expect(render(proxyLog())).toContain(">Key<");
	});
});

describe("Proxy log detail sheet", () => {
	it("has no Network & Policy tab", async () => {
		const { readFileSync } = await import("node:fs");
		const path = await import("node:path");
		const source = readFileSync(path.join(__dirname, "views/proxyLogDetailSheet.tsx"), "utf8");
		expect(source).not.toContain("Network");
		expect(source).not.toContain("proxy-detail-tab-network");
		expect(source).not.toContain("TabsTrigger");
	});
});
