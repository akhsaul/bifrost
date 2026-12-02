import { createFileRoute, Outlet, useChildMatches } from "@tanstack/react-router";
import { NoPermissionView } from "@/components/noPermissionView";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import ProxyDashboardPage from "./page";

function RouteComponent() {
	const hasLogsAccess = useRbac(RbacResource.Logs, RbacOperation.View);
	const hasRoutingRulesAccess = useRbac(RbacResource.RoutingRules, RbacOperation.View);
	const hasSettingsAccess = useRbac(RbacResource.Settings, RbacOperation.View);
	const childMatches = useChildMatches();

	if (childMatches.length > 0) {
		return hasLogsAccess || hasRoutingRulesAccess || hasSettingsAccess ? <Outlet /> : <NoPermissionView entity="proxy" />;
	}
	if (!hasLogsAccess) {
		return <NoPermissionView entity="proxy dashboard" />;
	}
	return <ProxyDashboardPage />;
}

export const Route = createFileRoute("/workspace/proxy")({
	component: RouteComponent,
});
