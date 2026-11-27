import { createFileRoute, Outlet, useChildMatches } from "@tanstack/react-router";
import { NoPermissionView } from "@/components/noPermissionView";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import CountTokenRulesPage from "./page";

function RouteComponent() {
	const hasAccess = useRbac(RbacResource.RoutingRules, RbacOperation.View);
	const childMatches = useChildMatches();
	if (!hasAccess) {
		return <NoPermissionView entity="count token rules" />;
	}
	return childMatches.length === 0 ? <CountTokenRulesPage /> : <Outlet />;
}

export const Route = createFileRoute("/workspace/count-token-rules")({
	component: RouteComponent,
});