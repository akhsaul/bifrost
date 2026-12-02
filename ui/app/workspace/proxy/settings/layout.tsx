import { createFileRoute, Outlet, useChildMatches } from "@tanstack/react-router";
import { NoPermissionView } from "@/components/noPermissionView";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import ProxySettingsPage from "./page";

function RouteComponent() {
	const hasSettingsAccess = useRbac(RbacResource.Settings, RbacOperation.View);
	const hasLogsAccess = useRbac(RbacResource.Logs, RbacOperation.View);
	const childMatches = useChildMatches();
	if (!hasSettingsAccess && !hasLogsAccess) {
		return <NoPermissionView entity="proxy settings" />;
	}
	return childMatches.length === 0 ? <ProxySettingsPage /> : <Outlet />;
}

export const Route = createFileRoute("/workspace/proxy/settings")({
	component: RouteComponent,
});
