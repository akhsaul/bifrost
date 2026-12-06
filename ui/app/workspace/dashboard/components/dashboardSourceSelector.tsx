import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";

export type DashboardSource = "all" | "general" | "proxy";

export const DASHBOARD_SOURCES: readonly DashboardSource[] = [
  "all",
  "general",
  "proxy",
];

const SOURCE_LABELS: Record<DashboardSource, string> = {
  all: "All",
  general: "General LLM",
  proxy: "Proxy",
};

/** Falls back to "all" so a stale or hand-edited URL never leaves the dashboard without a source. */
export function toDashboardSource(value: string): DashboardSource {
  return (DASHBOARD_SOURCES as readonly string[]).includes(value)
    ? (value as DashboardSource)
    : "all";
}

interface DashboardSourceSelectorProps {
  value: DashboardSource;
  onChange: (source: DashboardSource) => void;
}

/** Segmented control choosing which traffic feeds the dashboard stats and charts. */
export function DashboardSourceSelector({
  value,
  onChange,
}: DashboardSourceSelectorProps) {
  return (
    <Tabs
      value={value}
      onValueChange={(next) => onChange(toDashboardSource(next))}
    >
      <TabsList className="h-8" data-testid="dashboard-source-selector">
        {DASHBOARD_SOURCES.map((source) => (
          <TabsTrigger
            key={source}
            value={source}
            className="text-xs"
            data-testid={`dashboard-source-${source}`}
          >
            {SOURCE_LABELS[source]}
          </TabsTrigger>
        ))}
      </TabsList>
    </Tabs>
  );
}

/** Section title for one source's panel when "All" shows them side by side. */
export function dashboardSourceLabel(
  source: Exclude<DashboardSource, "all">,
): string {
  return SOURCE_LABELS[source];
}
