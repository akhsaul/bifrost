import { createFileRoute, Outlet, useChildMatches } from "@tanstack/react-router";
import SearchProvidersPage from "./providers/page";

function RouteComponent() {
	const childMatches = useChildMatches();
	return childMatches.length === 0 ? <SearchProvidersPage /> : <Outlet />;
}

export const Route = createFileRoute("/workspace/search")({
	component: RouteComponent,
});