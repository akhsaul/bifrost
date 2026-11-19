import { Button } from "@/components/ui/button";
import { ArrowRightLeft } from "lucide-react";

interface ProxyRulesEmptyStateProps {
	onAddClick: () => void;
	canCreate?: boolean;
}

export function ProxyRulesEmptyState({ onAddClick, canCreate = true }: ProxyRulesEmptyStateProps) {
	return (
		<div
			className="flex min-h-[80vh] w-full flex-col items-center justify-center gap-4 py-16 text-center"
			data-testid="proxy-rules-empty-state"
		>
			<div className="text-muted-foreground">
				<ArrowRightLeft className="h-[5.5rem] w-[5.5rem]" strokeWidth={1} />
			</div>
			<div className="flex flex-col gap-1">
				<h1 className="text-muted-foreground text-xl font-medium">
					Proxy rules redirect Antigravity chat requests using CEL conditions
				</h1>
				<div className="text-muted-foreground mx-auto mt-2 w-full max-w-[600px] text-sm font-normal">
					Intercept Antigravity chat requests (<code>/v1internal:streamGenerateContent</code>) and route them to alternative
					target providers and models based on system prompt, agent name, or request headers.
				</div>
				<div className="mx-auto mt-6 flex flex-row flex-wrap items-center justify-center gap-2">
					<Button data-testid="create-proxy-rule-btn" onClick={onAddClick} disabled={!canCreate}>
						New Proxy Rule
					</Button>
				</div>
			</div>
		</div>
	);
}
