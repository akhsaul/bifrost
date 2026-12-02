import "@/lib/i18n";
import { buildProxyLogQuery } from "@/lib/store/apis/proxyControlApi";
import type { ProxyLog, ProxyLogStats } from "@/lib/types/proxyControl";
import { readFileSync } from "node:fs";
import path from "node:path";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { ProxyFilterBar } from "./views/proxyFilterBar";
import { ProxyMetricStrip } from "./views/proxyMetricStrip";
import { ProxyTrafficTable } from "./views/proxyTrafficTable";

describe("Proxy navigation & Dashboard isolation", () => {
	it("relocates Proxy Rules out of models into top-level proxy navigation with Dashboard and Proxy Rules", () => {
		const navItemsPath = path.resolve(__dirname, "../../../components/navigation/navItems.tsx");
		const source = readFileSync(navItemsPath, "utf8");

		expect(source).toContain('id: "proxy"');
		expect(source).toContain('id: "proxy.dashboard"');
		expect(source).toContain('url: "/workspace/proxy"');
		expect(source).toContain('id: "proxy.rules"');
		expect(source).toContain('url: "/workspace/proxy/rules"');
		expect(source).not.toContain('id: "models.proxy-rules"');
	});

	it("renders ProxyMetricStrip with Total, Allowed/Routed, Blocked, Errors, and Avg Latency", () => {
		const stats: ProxyLogStats = {
			total_requests: 12,
			success_count: 8,
			blocked_count: 3,
			error_count: 1,
			routed_count: 4,
			passthrough_count: 2,
			tunneled_count: 2,
			average_latency: 18.4,
			total_bytes: 2048,
			total_tokens: 1200,
			total_cost: 0.04,
		};

		const html = renderToStaticMarkup(<ProxyMetricStrip stats={stats} loading={false} />);
		expect(html).toContain("Total Traffic");
		expect(html).toContain("12");
		expect(html).toContain("Allowed / Routed");
		expect(html).toContain("Blocked");
		expect(html).toContain("Errors");
		expect(html).toContain("Avg Latency");
		expect(html).toContain("18.4 ms");
	});

	it("renders ProxyTrafficTable rows with channel, disposition, domain, path, and rule badges", () => {
		const logs: ProxyLog[] = [
			{
				id: "pl-1",
				timestamp: "2026-11-28T14:00:00Z",
				created_at: "2026-11-28T14:00:00Z",
				proxy_scope: "antigravity",
				entry_channel: "forward_proxy",
				http_method: "CONNECT",
				target_domain: "play.googleapis.com:443",
				endpoint_path: "",
				disposition: "blocked",
				status: "blocked",
				status_code: 403,
				stream: false,
				latency: 0.4,
				bytes_in: 0,
				bytes_out: 0,
				block_rule_id: "br-1",
				block_rule_name: "Block Play Telemetry",
				block_action: "refuse_tunnel",
				content_hidden: false,
			},
			{
				id: "pl-2",
				timestamp: "2026-11-28T14:01:00Z",
				created_at: "2026-11-28T14:01:00Z",
				proxy_scope: "antigravity",
				entry_channel: "passthrough",
				http_method: "POST",
				target_domain: "daily-cloudcode-pa.googleapis.com",
				endpoint_path: "/v1internal:fetchUserInfo",
				disposition: "passthrough",
				status: "success",
				status_code: 200,
				stream: false,
				latency: 22.1,
				bytes_in: 16,
				bytes_out: 64,
				content_hidden: false,
			},
		];

		const html = renderToStaticMarkup(
			<ProxyTrafficTable
				logs={logs}
				totalItems={2}
				pagination={{ limit: 25, offset: 0, sort_by: "timestamp", order: "desc" }}
				onPaginationChange={() => {}}
				onSelectLog={() => {}}
			/>,
		);

		expect(html).toContain("play.googleapis.com:443");
		expect(html).toContain("Block Play Telemetry");
		expect(html).toContain("/v1internal:fetchUserInfo");
		expect(html).toContain("Forward Proxy");
		expect(html).toContain("Passthrough");
	});

	it("scopes buildProxyLogQuery to proxy_scope=antigravity when provided", () => {
		const qs = buildProxyLogQuery(
			{
				proxy_scope: "antigravity",
				status: ["blocked"],
				entry_channels: ["forward_proxy"],
			},
			{ limit: 25, offset: 0, sort_by: "timestamp", order: "desc" },
		);
		expect(qs).toContain("proxy_scope=antigravity");
		expect(qs).toContain("status=blocked");
		expect(qs).toContain("entry_channels=forward_proxy");
	});

	it("renders ProxyFilterBar controls and filter options from filterdata", () => {
		const html = renderToStaticMarkup(
			<ProxyFilterBar
				value={{
					search: "fetchUserInfo",
					timeRange: "24h",
					status: "all",
					entryChannel: "all",
					disposition: "all",
					targetDomain: "all",
					httpMethod: "all",
				}}
				filterData={{
					target_domains: ["daily-cloudcode-pa.googleapis.com", "play.googleapis.com"],
					http_methods: ["POST", "CONNECT"],
					entry_channels: ["inference", "chat", "passthrough", "forward_proxy"],
					dispositions: ["routed", "passthrough", "tunneled", "blocked", "error"],
					block_rules: [],
					matched_rules: [],
				}}
				onChange={() => {}}
				onReset={() => {}}
			/>,
		);
		expect(html).toContain('data-testid="proxy-filter-bar"');
		expect(html).toContain('value="fetchUserInfo"');
		expect(html).toContain("proxy-filter-status");
		expect(html).toContain("proxy-filter-channel");
		expect(html).toContain("proxy-filter-disposition");
		expect(html).toContain("proxy-filter-domain");
		expect(html).toContain("proxy-filter-method");
	});
});
