import { Button } from "@/components/ui/button";
import { Hash } from "lucide-react";

interface CountTokenRulesEmptyStateProps {
	onAddClick: () => void;
	canCreate?: boolean;
}

export function CountTokenRulesEmptyState({ onAddClick, canCreate = true }: CountTokenRulesEmptyStateProps) {
	return (
		<div
			className="flex min-h-[80vh] w-full flex-col items-center justify-center gap-4 py-16 text-center"
			data-testid="count-token-rules-empty-state"
		>
			<div className="text-muted-foreground">
				<Hash className="h-[5.5rem] w-[5.5rem]" strokeWidth={1} />
			</div>
			<div className="flex flex-col gap-1">
				<h1 className="text-muted-foreground text-xl font-medium">Route POST /v1/count_tokens requests using CEL conditions</h1>
				<div className="text-muted-foreground mx-auto mt-2 w-full max-w-[600px] text-sm font-normal">
					Map custom model aliases (e.g., <code>supermemory-fast</code>) or specific request headers on <code>POST /v1/count_tokens</code>{" "}
					directly to a target provider, optional target model, and optional API key.
				</div>
				<div className="mx-auto mt-6 flex flex-row flex-wrap items-center justify-center gap-2">
					<Button data-testid="create-count-token-rule-btn" onClick={onAddClick} disabled={!canCreate}>
						New Count Token Rule
					</Button>
				</div>
			</div>
		</div>
	);
}