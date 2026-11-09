import { createFileRoute } from "@tanstack/react-router";
import SearchRoutingRulesPage from "./page";

export const Route = createFileRoute("/workspace/search/routing-rules")({
	component: SearchRoutingRulesPage,
});