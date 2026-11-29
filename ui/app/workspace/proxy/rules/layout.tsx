import { createFileRoute, Outlet, useChildMatches } from "@tanstack/react-router";
import { NoPermissionView } from "@/components/noPermissionView";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import ProxyRulesSubPage from "./page";

function RouteComponent() {
	const hasAccess = useRbac(RbacResource.RoutingRules, RbacOperation.View);
	const childMatches = useChildMatches();
	if (!hasAccess) {
		return <NoPermissionView entity="proxy rules" />;
	}
	return childMatches.length === 0 ? <ProxyRulesSubPage /> : <Outlet />;
}

export const Route = createFileRoute("/workspace/proxy/rules")({
	component: RouteComponent,
});
