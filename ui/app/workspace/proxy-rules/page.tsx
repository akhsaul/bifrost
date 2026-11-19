/**
 * Proxy Rules Page
 * Main container for Antigravity proxy rules management
 */

import { ProxyRulesView } from "./views/proxyRulesView";

export default function ProxyRulesPage() {
	return (
		<div className="no-padding-parent mx-auto flex h-[calc(var(--app-content-viewport)_-_var(--app-bottom-padding))] min-h-0 w-full flex-col overflow-hidden p-4">
			<ProxyRulesView />
		</div>
	);
}
