/**
 * Count Token Rules View
 * Main orchestrator component for POST /v1/count_tokens routing rules management
 */

import { LoadErrorView } from "@/components/loadErrorView";
import PageTitle from "@/components/pageTitle";
import { Button } from "@/components/ui/button";
import { useDebouncedValue } from "@/hooks/useDebounce";
import { useGetCountTokenRulesQuery } from "@/lib/store/apis/countTokenRulesApi";
import { CountTokenRule } from "@/lib/types/countTokenRules";
import { showLoadError } from "@/lib/utils/loadError";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import { Plus } from "lucide-react";
import { useCallback, useMemo, useState } from "react";
import { CountTokenRuleInfoSheet } from "./countTokenRuleInfoSheet";
import { CountTokenRuleSheet } from "./countTokenRuleSheet";
import { CountTokenRulesEmptyState } from "./countTokenRulesEmptyState";
import { CountTokenRulesTable } from "./countTokenRulesTable";

const POLLING_INTERVAL = 5000;

const countTokenRulesTooltip = (
	<div className="space-y-1.5">
		<p>
			Manage dedicated CEL routing rules for <code>POST /v1/count_tokens</code> requests and Turn-1{" "}
			<code>total_tokens</code> evaluation in Routing and Proxy Rules.
		</p>
		<p className="text-xs">
			Conditions match the original incoming client <code>model</code>, <code>provider</code>, and <code>headers</code>{" "}
			before routing target rewrites (unless an earlier <code>chain_rule</code> already rewrote them).
		</p>
	</div>
);

export function CountTokenRulesView() {
	const [dialogOpen, setDialogOpen] = useState(false);
	const [editingRule, setEditingRule] = useState<CountTokenRule | null>(null);
	const [infoSheetOpen, setInfoSheetOpen] = useState(false);
	const [selectedRule, setSelectedRule] = useState<CountTokenRule | null>(null);
	const [search, setSearch] = useState("");

	const debouncedSearch = useDebouncedValue(search, 300);

	// Permissions
	const canCreate = useRbac(RbacResource.RoutingRules, RbacOperation.Create);
	const canDelete = useRbac(RbacResource.RoutingRules, RbacOperation.Delete);
	const canUpdate = useRbac(RbacResource.RoutingRules, RbacOperation.Update);

	// API
	const {
		data: rulesData,
		isLoading,
		error,
		refetch,
	} = useGetCountTokenRulesQuery(undefined, {
		pollingInterval: POLLING_INTERVAL,
	});

	const rules = rulesData?.rules || [];
	const sortedRules = useMemo(() => [...rules].sort((a, b) => a.priority - b.priority), [rules]);

	const selectedRuleIndex = useMemo(
		() => (selectedRule ? sortedRules.findIndex((r) => r.id === selectedRule.id) : -1),
		[selectedRule, sortedRules],
	);

	const handleCreateNew = () => {
		setEditingRule(null);
		setDialogOpen(true);
	};

	const handleEdit = (rule: CountTokenRule) => {
		setEditingRule(rule);
		setDialogOpen(true);
	};

	const handleRowClick = (rule: CountTokenRule) => {
		setSelectedRule(rule);
		setInfoSheetOpen(true);
	};

	const handleRuleNavigate = useCallback(
		(direction: "prev" | "next") => {
			const newIndex = direction === "prev" ? selectedRuleIndex - 1 : selectedRuleIndex + 1;
			if (newIndex >= 0 && newIndex < sortedRules.length) {
				setSelectedRule(sortedRules[newIndex]);
			}
		},
		[selectedRuleIndex, sortedRules],
	);

	const handleDialogOpenChange = (open: boolean) => {
		setDialogOpen(open);
		if (!open) {
			setEditingRule(null);
		}
	};

	if (showLoadError(error, rulesData)) {
		return <LoadErrorView entity="count token rules" error={error} onRetry={() => void refetch()} testId="count-token-rules-load-error" />;
	}

	if (!isLoading && rules.length === 0 && !debouncedSearch) {
		return (
			<>
				<PageTitle>{countTokenRulesTooltip}</PageTitle>
				<CountTokenRulesEmptyState onAddClick={handleCreateNew} canCreate={canCreate} />
				<CountTokenRuleSheet open={dialogOpen} onOpenChange={handleDialogOpenChange} editingRule={editingRule} />
			</>
		);
	}

	return (
		<div className="flex flex-col overflow-y-auto">
			<PageTitle>{countTokenRulesTooltip}</PageTitle>

			<CountTokenRulesTable
				rules={sortedRules}
				isLoading={isLoading}
				onEdit={handleEdit}
				onRowClick={handleRowClick}
				canDelete={canDelete}
				canUpdate={canUpdate}
				search={search}
				onSearchChange={setSearch}
				actions={
					canCreate && (
						<Button
							data-testid="create-count-token-rule-btn"
							onClick={handleCreateNew}
							disabled={isLoading}
							className="gap-2"
							aria-label="Add count token rule"
						>
							<Plus className="h-4 w-4" />
							<span className="hidden sm:inline">Add Rule</span>
						</Button>
					)
				}
			/>

			<CountTokenRuleSheet open={dialogOpen} onOpenChange={handleDialogOpenChange} editingRule={editingRule} />
			<CountTokenRuleInfoSheet
				rule={selectedRule}
				open={infoSheetOpen}
				onOpenChange={setInfoSheetOpen}
				onEdit={handleEdit}
				onNavigate={handleRuleNavigate}
				hasPrev={selectedRuleIndex > 0}
				hasNext={selectedRuleIndex >= 0 && selectedRuleIndex < sortedRules.length - 1}
			/>
		</div>
	);
}