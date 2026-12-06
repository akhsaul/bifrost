import { type RefObject, type ReactNode, useRef } from "react";
import type { DashboardSource } from "./dashboardSourceSelector";
import { dashboardSourceLabel } from "./dashboardSourceSelector";

export type PanelSource = Exclude<DashboardSource, "all">;

export const PANEL_SOURCES: readonly PanelSource[] = ["general", "proxy"];

/** One ref per panel source, so a tab shown twice (general and proxy) can be read for export from both. */
export type PanelRefs<T> = Record<PanelSource, RefObject<T | null>>;

/** Creates the per-source refs of one tab. The hook order is fixed: one useRef per panel source. */
export function usePanelRefs<T>(): PanelRefs<T> {
	const general = useRef<T>(null);
	const proxy = useRef<T>(null);
	return { general, proxy };
}

/** The panels a source selection shows: both in "all", otherwise just the chosen one. */
export function panelSources(source: DashboardSource): readonly PanelSource[] {
	return source === "all" ? PANEL_SOURCES : [source];
}

interface SourcePanelsProps {
	source: DashboardSource;
	/** Test id prefix; each panel gets `${testIdPrefix}-${panelSource}`. */
	testIdPrefix: string;
	/** Renders one panel. `index` is 0 for the first panel, so callers can attach a single ref to it. */
	children: (panelSource: PanelSource, index: number) => ReactNode;
}

/**
 * Renders a tab once per selected source. In "all" each panel gets a heading so the
 * general LLM and proxy numbers stay visibly separate.
 */
export function SourcePanels({ source, testIdPrefix, children }: SourcePanelsProps) {
	return (
		<>
			{panelSources(source).map((panelSource, index) => (
				<section key={panelSource} data-testid={`${testIdPrefix}-${panelSource}`} className="mb-6 last:mb-0">
					{source === "all" && <h2 className="text-muted-foreground mb-2 text-sm font-medium">{dashboardSourceLabel(panelSource)}</h2>}
					{children(panelSource, index)}
				</section>
			))}
		</>
	);
}

/** Keeps the original test id for the general panel and suffixes the others, so ids stay unique when both render. */
export function panelTestId(testIdPrefix: string, panelSource: PanelSource): string {
	return panelSource === "general" ? testIdPrefix : `${testIdPrefix}-${panelSource}`;
}
