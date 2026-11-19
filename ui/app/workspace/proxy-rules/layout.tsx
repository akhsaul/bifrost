import { createFileRoute, Outlet, useChildMatches } from "@tanstack/react-router";
import { NoPermissionView } from "@/components/noPermissionView";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import ProxyRulesPage from "./page";

function RouteComponent() {
	const hasAccess = useRbac(RbacResource.RoutingRules, RbacOperation.View);
	const childMatches = useChildMatches();
	if (!hasAccess) {
		return <NoPermissionView entity="proxy rules" />;
	}
	return childMatches.length === 0 ? <ProxyRulesPage /> : <Outlet />;
}

export const Route = createFileRoute("/workspace/proxy-rules")({
	component: RouteComponent,
});
