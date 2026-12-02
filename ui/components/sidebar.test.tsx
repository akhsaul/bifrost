import "@/lib/i18n";
import { SidebarProvider } from "@/components/ui/sidebar";
import { ArrowRightLeft, ChartColumnBig, Settings } from "lucide-react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import type { NavItem } from "./navigation/navItem";

vi.mock("@tanstack/react-router", () => ({
	Link: ({ to, children, ...props }: { to: string; children: React.ReactNode; [key: string]: unknown }) => (
		<a href={to} {...props}>
			{children}
		</a>
	),
	useLocation: () => ({ pathname: "/workspace/proxy/rules", searchStr: "" }),
	useNavigate: () => vi.fn(),
}));

vi.mock("@/components/ui/popover", () => ({
	Popover: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
	PopoverTrigger: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
	PopoverContent: ({ children, ...props }: { children: React.ReactNode; [key: string]: unknown }) => (
		<div {...props}>{children}</div>
	),
}));

import { isSidebarRouteMatch, SidebarNavItem } from "./sidebar";

const proxyNavItem: NavItem = {
	id: "proxy",
	title: "Proxy",
	url: "/workspace/proxy",
	icon: ArrowRightLeft,
	hasAccess: true,
	subItems: [
		{
			id: "proxy.dashboard",
			title: "Dashboard",
			url: "/workspace/proxy",
			icon: ChartColumnBig,
			hasAccess: true,
		},
		{
			id: "proxy.rules",
			title: "Proxy Rules",
			url: "/workspace/proxy/rules",
			icon: ArrowRightLeft,
			hasAccess: true,
		},
		{
			id: "proxy.settings",
			title: "Proxy Settings",
			url: "/workspace/proxy/settings",
			icon: Settings,
			hasAccess: true,
		},
	],
};

function renderProxyNav(pathname: string, collapsed: boolean): string {
	return renderToStaticMarkup(
		<SidebarProvider defaultOpen={!collapsed}>
			<SidebarNavItem
				item={proxyNavItem}
				isActive={false}
				isWebSocketConnected={false}
				isExpanded={!collapsed}
				pathname={pathname}
				search=""
				isSidebarCollapsed={collapsed}
				expandSidebar={() => {}}
			/>
		</SidebarProvider>,
	);
}

function extractElementTag(html: string, testId: string): string {
	const idx = html.indexOf(`data-testid="${testId}"`);
	expect(idx).toBeGreaterThan(-1);
	const start = html.lastIndexOf("<", idx);
	const end = html.indexOf(">", idx);
	return html.slice(start, end + 1);
}

describe("isSidebarRouteMatch", () => {
	it("matches /workspace/proxy strictly after trailing-slash normalization", () => {
		expect(isSidebarRouteMatch("/workspace/proxy", "/workspace/proxy")).toBe(true);
		expect(isSidebarRouteMatch("/workspace/proxy/", "/workspace/proxy")).toBe(true);
		expect(isSidebarRouteMatch("/workspace/proxy/rules", "/workspace/proxy")).toBe(false);
		expect(isSidebarRouteMatch("/workspace/proxy/settings", "/workspace/proxy")).toBe(false);
	});

	it("matches Proxy Rules and Proxy Settings exclusively on their own routes", () => {
		expect(isSidebarRouteMatch("/workspace/proxy/rules", "/workspace/proxy/rules")).toBe(true);
		expect(isSidebarRouteMatch("/workspace/proxy/rules/", "/workspace/proxy/rules")).toBe(true);
		expect(isSidebarRouteMatch("/workspace/proxy/settings", "/workspace/proxy/rules")).toBe(false);

		expect(isSidebarRouteMatch("/workspace/proxy/settings", "/workspace/proxy/settings")).toBe(true);
		expect(isSidebarRouteMatch("/workspace/proxy/rules", "/workspace/proxy/settings")).toBe(false);
	});
});

describe("Proxy sidebar sub-item active classes", () => {
	it("highlights only Proxy Rules in expanded mode when on /workspace/proxy/rules", () => {
		const html = renderProxyNav("/workspace/proxy/rules", false);
		const dashboardTag = extractElementTag(html, "sidebar-subitem-link-dashboard");
		const rulesTag = extractElementTag(html, "sidebar-subitem-link-proxy-rules");
		const settingsTag = extractElementTag(html, "sidebar-subitem-link-proxy-settings");

		expect(rulesTag).toContain("bg-sidebar-accent text-primary");
		expect(dashboardTag).not.toContain("bg-sidebar-accent text-primary");
		expect(settingsTag).not.toContain("bg-sidebar-accent text-primary");
	});

	it("highlights only Proxy Settings in expanded mode when on /workspace/proxy/settings", () => {
		const html = renderProxyNav("/workspace/proxy/settings", false);
		const dashboardTag = extractElementTag(html, "sidebar-subitem-link-dashboard");
		const rulesTag = extractElementTag(html, "sidebar-subitem-link-proxy-rules");
		const settingsTag = extractElementTag(html, "sidebar-subitem-link-proxy-settings");

		expect(settingsTag).toContain("bg-sidebar-accent text-primary");
		expect(dashboardTag).not.toContain("bg-sidebar-accent text-primary");
		expect(rulesTag).not.toContain("bg-sidebar-accent text-primary");
	});

	it("highlights only Dashboard in expanded mode when on /workspace/proxy", () => {
		const html = renderProxyNav("/workspace/proxy", false);
		const dashboardTag = extractElementTag(html, "sidebar-subitem-link-dashboard");
		const rulesTag = extractElementTag(html, "sidebar-subitem-link-proxy-rules");
		const settingsTag = extractElementTag(html, "sidebar-subitem-link-proxy-settings");

		expect(dashboardTag).toContain("bg-sidebar-accent text-primary");
		expect(rulesTag).not.toContain("bg-sidebar-accent text-primary");
		expect(settingsTag).not.toContain("bg-sidebar-accent text-primary");
	});

	it("highlights only the active sub-item in collapsed flyout mode", () => {
		const rulesHtml = renderProxyNav("/workspace/proxy/rules", true);
		expect(extractElementTag(rulesHtml, "sidebar-subitem-link-proxy-rules")).toContain("bg-sidebar-accent text-primary");
		expect(extractElementTag(rulesHtml, "sidebar-subitem-link-dashboard")).not.toContain("bg-sidebar-accent text-primary");
		expect(extractElementTag(rulesHtml, "sidebar-subitem-link-proxy-settings")).not.toContain("bg-sidebar-accent text-primary");

		const settingsHtml = renderProxyNav("/workspace/proxy/settings", true);
		expect(extractElementTag(settingsHtml, "sidebar-subitem-link-proxy-settings")).toContain("bg-sidebar-accent text-primary");
		expect(extractElementTag(settingsHtml, "sidebar-subitem-link-dashboard")).not.toContain("bg-sidebar-accent text-primary");
		expect(extractElementTag(settingsHtml, "sidebar-subitem-link-proxy-rules")).not.toContain("bg-sidebar-accent text-primary");
	});
});
