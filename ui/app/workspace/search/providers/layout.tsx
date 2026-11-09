import { createFileRoute } from "@tanstack/react-router";
import SearchProvidersPage from "./page";

export const Route = createFileRoute("/workspace/search/providers")({
	component: SearchProvidersPage,
});