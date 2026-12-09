/**
 * CEL Rule Builder for Search Routing Rules
 * Wraps the reusable CELRuleBuilder with search-routing-specific fields,
 * cel-go compatible converter, and an interactive CEL variable reference panel.
 */

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CELBuilderMode, CELRuleBuilder as BaseCELRuleBuilder } from "@/components/ui/custom/celBuilder";
import {
	SEARCH_CEL_VARIABLES_REFERENCE,
	convertSearchRuleGroupToCEL,
	getSearchRoutingFields,
} from "@/lib/config/celFieldsSearch";
import { celOperatorsRouting } from "@/lib/config/celOperatorsRouting";
import { validateRegexPattern } from "@/lib/utils/celConverterRouting";
import { BookOpen, CheckCircle2, ChevronDown, ChevronRight, Copy, Loader2 } from "lucide-react";
import { useMemo, useState } from "react";
import { RuleGroupType } from "react-querybuilder";
import { toast } from "sonner";

interface CELRuleBuilderProps {
	onChange?: (celExpression: string, query: RuleGroupType) => void;
	initialQuery?: RuleGroupType;
	providers?: string[];
	models?: string[];
	allowCustomModels?: boolean;
	isLoading?: boolean;
	allowCelMode?: boolean;
	initialMode?: CELBuilderMode;
	initialCel?: string;
	onModeChange?: (mode: CELBuilderMode) => void;
	celError?: string | null;
	celValid?: boolean;
	isValidating?: boolean;
	onValidateCel?: () => void;
}

const CATEGORIES = ["Request & Model", "Search Context", "Governance & Usage"] as const;

export function CELRuleBuilder({
	onChange,
	initialQuery,
	providers = [],
	models = [],
	isLoading = false,
	allowCustomModels = true,
	allowCelMode = true,
	initialMode = "builder",
	initialCel = "",
	onModeChange,
	celError = null,
	celValid = false,
	isValidating = false,
	onValidateCel,
}: CELRuleBuilderProps) {
	const fields = useMemo(() => getSearchRoutingFields(providers, models), [providers, models]);
	const [showReference, setShowReference] = useState(false);

	const handleCopyExample = async (example: string) => {
		try {
			await navigator.clipboard.writeText(example);
			toast.success(`Copied example: ${example}`);
		} catch {
			toast.info(example);
		}
	};

	return (
		<div className="space-y-3">
			<BaseCELRuleBuilder
				onChange={onChange}
				initialQuery={initialQuery}
				isLoading={isLoading}
				fields={fields}
				operators={celOperatorsRouting}
				convertToCEL={convertSearchRuleGroupToCEL}
				validateRegex={validateRegexPattern}
				builderContext={{ allowCustomModels }}
				allowCelMode={allowCelMode}
				initialMode={initialMode}
				initialCel={initialCel}
				onModeChange={onModeChange}
				celError={celError}
			/>

			<div className="flex flex-wrap items-center justify-between gap-2">
				<Button
					type="button"
					variant="ghost"
					size="sm"
					onClick={() => setShowReference((prev) => !prev)}
					className="text-muted-foreground hover:text-foreground h-7 gap-1.5 px-2 text-xs"
					data-testid="search-cel-reference-toggle"
				>
					{showReference ? <ChevronDown className="h-3.5 w-3.5" /> : <ChevronRight className="h-3.5 w-3.5" />}
					<BookOpen className="h-3.5 w-3.5" />
					CEL Variables Reference ({SEARCH_CEL_VARIABLES_REFERENCE.length} variables)
				</Button>

				<div className="flex items-center gap-2">
					{isValidating && (
						<span className="text-muted-foreground flex items-center gap-1 text-xs">
							<Loader2 className="h-3 w-3 animate-spin" />
							Validating CEL...
						</span>
					)}
					{!isValidating && celValid && !celError && (
						<span className="flex items-center gap-1 text-xs text-emerald-600 dark:text-emerald-400" data-testid="search-cel-valid-badge">
							<CheckCircle2 className="h-3.5 w-3.5" />
							Valid CEL
						</span>
					)}
					{onValidateCel && (
						<Button
							type="button"
							variant="outline"
							size="sm"
							onClick={onValidateCel}
							disabled={isValidating}
							className="h-7 px-2.5 text-xs"
							data-testid="search-cel-validate-btn"
						>
							Validate CEL
						</Button>
					)}
				</div>
			</div>

			{showReference && (
				<div className="bg-muted/30 space-y-3 rounded-md border p-3" data-testid="search-cel-reference-panel">
					<p className="text-muted-foreground text-xs">
						All variables below are guaranteed defined with safe defaults (empty string, <code>0</code>, or empty map). Click any example
						to copy it.
					</p>
					{CATEGORIES.map((category) => (
						<div key={category} className="space-y-1.5">
							<h4 className="text-xs font-semibold">{category}</h4>
							<div className="grid grid-cols-1 gap-1.5 md:grid-cols-2">
								{SEARCH_CEL_VARIABLES_REFERENCE.filter((v) => v.category === category).map((v) => (
									<div key={v.name} className="bg-background flex flex-col justify-between gap-1 rounded border p-2 text-xs">
										<div className="flex items-center justify-between gap-2">
											<code className="font-mono font-semibold">{v.name}</code>
											<Badge variant="outline" className="font-mono text-[10px]">
												{v.type}
											</Badge>
										</div>
										<p className="text-muted-foreground text-[11px]">{v.description}</p>
										<button
											type="button"
											onClick={() => handleCopyExample(v.example)}
											className="bg-muted/50 hover:bg-muted flex items-center justify-between gap-1 rounded px-1.5 py-1 text-left font-mono text-[11px] transition-colors"
											title="Copy example"
										>
											<span className="truncate">{v.example}</span>
											<Copy className="text-muted-foreground h-3 w-3 shrink-0" />
										</button>
									</div>
								))}
							</div>
						</div>
					))}
				</div>
			)}
		</div>
	);
}
