import type { ReactNode } from "react";
import type { DashboardSource } from "./dashboardSourceSelector";

/** Every source ("all", "general", "proxy") renders as a single unified panel. */
export function panelSources(source: DashboardSource): readonly DashboardSource[] {
	return [source];
}

interface SourcePanelsProps {
	source: DashboardSource;
	/** Test id prefix; the unified panel gets `${testIdPrefix}-${source}`. */
	testIdPrefix: string;
	children: (panelSource: DashboardSource, index: number) => ReactNode;
}

/**
 * Renders the single unified view for the active dashboard source.
 */
export function SourcePanels({ source, testIdPrefix, children }: SourcePanelsProps) {
	return (
		<section key={source} data-testid={`${testIdPrefix}-${source}`}>
			{children(source, 0)}
		</section>
	);
}

/** Keeps the canonical test id across sources in the unified view. */
export function panelTestId(testIdPrefix: string, source: DashboardSource): string {
	return source === "proxy" ? `${testIdPrefix}-proxy` : testIdPrefix;
}
