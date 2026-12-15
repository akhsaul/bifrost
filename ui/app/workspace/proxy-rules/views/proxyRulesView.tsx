/**
 * Proxy Rules View
 * Main orchestrator component for Antigravity proxy rules management
 */

import { LoadErrorView } from "@/components/loadErrorView";
import PageTitle from "@/components/pageTitle";
import { Button } from "@/components/ui/button";
import { useDebouncedValue } from "@/hooks/useDebounce";
import { useGetProxyRulesQuery } from "@/lib/store/apis/proxyRulesApi";
import { ProxyRule } from "@/lib/types/proxyRules";
import { showLoadError } from "@/lib/utils/loadError";
import { RbacOperation, RbacResource, useRbac } from "@enterprise/lib";
import { Plus } from "lucide-react";
import { useCallback, useMemo, useState } from "react";
import { ProxyRuleInfoSheet } from "./proxyRuleInfoSheet";
import { ProxyRuleSheet } from "./proxyRuleSheet";
import { ProxyRulesEmptyState } from "./proxyRulesEmptyState";
import { ProxyRulesTable } from "./proxyRulesTable";

const POLLING_INTERVAL = 5000;

export function ProxyRulesView() {
	const [dialogOpen, setDialogOpen] = useState(false);
	const [editingRule, setEditingRule] = useState<ProxyRule | null>(null);
	const [duplicatingRule, setDuplicatingRule] = useState<ProxyRule | null>(null);
	const [infoSheetOpen, setInfoSheetOpen] = useState(false);
	const [selectedRule, setSelectedRule] = useState<ProxyRule | null>(null);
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
	} = useGetProxyRulesQuery(undefined, {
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
		setDuplicatingRule(null);
		setDialogOpen(true);
	};

	const handleEdit = (rule: ProxyRule) => {
		setDuplicatingRule(null);
		setEditingRule(rule);
		setDialogOpen(true);
	};

	const handleDuplicate = (rule: ProxyRule) => {
		setEditingRule(null);
		setDuplicatingRule(rule);
		setDialogOpen(true);
	};

	const handleRowClick = (rule: ProxyRule) => {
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
			setDuplicatingRule(null);
		}
	};

	if (showLoadError(error, rulesData)) {
		return <LoadErrorView entity="proxy rules" error={error} onRetry={() => void refetch()} testId="proxy-rules-load-error" />;
	}

	// True empty state: no rules at all and no search query
	if (!isLoading && rules.length === 0 && !debouncedSearch) {
		return (
			<>
				<ProxyRulesEmptyState onAddClick={handleCreateNew} canCreate={canCreate} />
				<ProxyRuleSheet
					open={dialogOpen}
					onOpenChange={handleDialogOpenChange}
					editingRule={editingRule}
					duplicatingRule={duplicatingRule}
				/>
			</>
		);
	}

	return (
		<div className="flex flex-col overflow-y-auto">
			<PageTitle>Manage CEL-based proxy rules for Antigravity proxy requests</PageTitle>

			<ProxyRulesTable
				rules={sortedRules}
				isLoading={isLoading}
				onEdit={handleEdit}
				onDuplicate={handleDuplicate}
				onRowClick={handleRowClick}
				canCreate={canCreate}
				canDelete={canDelete}
				canUpdate={canUpdate}
				search={search}
				onSearchChange={setSearch}
				actions={
					canCreate && (
						<Button
							data-testid="create-proxy-rule-btn"
							onClick={handleCreateNew}
							disabled={isLoading}
							className="gap-2"
							aria-label="Add proxy rule"
						>
							<Plus className="h-4 w-4" />
							<span className="hidden sm:inline">Add Rule</span>
						</Button>
					)
				}
			/>

			<ProxyRuleSheet open={dialogOpen} onOpenChange={handleDialogOpenChange} editingRule={editingRule} duplicatingRule={duplicatingRule} />
			<ProxyRuleInfoSheet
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