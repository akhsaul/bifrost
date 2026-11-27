/**
 * CEL Rule Builder for Count Token Rules
 * Visual Query Builder and Raw CEL editor strictly scoped to model, provider, and headers.
 */

import { CELBuilderMode, CELRuleBuilder as BaseCELRuleBuilder } from "@/components/ui/custom/celBuilder";
import { getCountTokenFields } from "@/lib/config/celFieldsCountToken";
import { celOperatorsRouting } from "@/lib/config/celOperatorsRouting";
import { convertRuleGroupToCEL, validateRegexPattern } from "@/lib/utils/celConverterRouting";
import { useMemo } from "react";
import { RuleGroupType } from "react-querybuilder";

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
}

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
}: CELRuleBuilderProps) {
	const fields = useMemo(() => getCountTokenFields(providers, models), [providers, models]);

	return (
		<BaseCELRuleBuilder
			onChange={onChange}
			initialQuery={initialQuery}
			isLoading={isLoading}
			fields={fields}
			operators={celOperatorsRouting}
			convertToCEL={convertRuleGroupToCEL}
			validateRegex={validateRegexPattern}
			builderContext={{ allowCustomModels }}
			allowCelMode={allowCelMode}
			initialMode={initialMode}
			initialCel={initialCel}
			onModeChange={onModeChange}
			celError={celError}
		/>
	);
}