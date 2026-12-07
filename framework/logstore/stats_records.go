package logstore

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
)

// IsProxyDashboardInference reports whether a ProxyLog entry represents LLM
// inference traffic counted under source="proxy" on the Workspace Dashboard.
// Only inference requests matching streamGenerateContent under the proxy scope
// (excluding forward_proxy tunnels and passthrough calls) qualify.
func IsProxyDashboardInference(entry *ProxyLog) bool {
	if entry == nil {
		return false
	}
	if entry.ProxyScope != "" && entry.ProxyScope != "antigravity" {
		return false
	}
	return strings.Contains(strings.ToLower(entry.EndpointPath), "streamgeneratecontent") &&
		entry.EntryChannel != "forward_proxy" &&
		!entry.IsPassthrough
}

func nonEmptyStringPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func cloneStringPtr(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	v := *s
	return &v
}

func cloneFloat64Ptr(f *float64) *float64 {
	if f == nil {
		return nil
	}
	v := *f
	return &v
}

func cloneIntPtr(i *int) *int {
	if i == nil {
		return nil
	}
	v := *i
	return &v
}

func marshalStringSliceJSON(items []string) *string {
	if len(items) == 0 {
		return nil
	}
	b, err := sonic.Marshal(items)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

// sanitizeStatMetadataJSON removes system-internal metadata keys from a raw
// metadata JSON string or parsed map so llm_stat_records retains only caller
// metadata tags. Returns nil if no valid caller metadata keys remain.
func sanitizeStatMetadataJSON(parsed map[string]interface{}, raw *string) *string {
	if len(parsed) > 0 {
		cleaned := make(map[string]interface{}, len(parsed))
		for k, v := range parsed {
			if isMetadataSystemKey(k) || !isValidMetadataKey(k) || v == nil {
				continue
			}
			cleaned[k] = v
		}
		if len(cleaned) == 0 {
			return nil
		}
		b, err := sonic.Marshal(cleaned)
		if err != nil {
			return nil
		}
		s := string(b)
		return &s
	}
	if raw == nil || *raw == "" || *raw == "{}" {
		return nil
	}
	var decoded map[string]interface{}
	if err := sonic.UnmarshalString(*raw, &decoded); err != nil || len(decoded) == 0 {
		return nil
	}
	cleaned := make(map[string]interface{}, len(decoded))
	hasSystemOrInvalid := false
	for k, v := range decoded {
		if isMetadataSystemKey(k) || !isValidMetadataKey(k) || v == nil {
			hasSystemOrInvalid = true
			continue
		}
		cleaned[k] = v
	}
	if len(cleaned) == 0 {
		return nil
	}
	if !hasSystemOrInvalid {
		v := *raw
		return &v
	}
	b, err := sonic.Marshal(cleaned)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

func extractCachedTokens(usage *schemas.BifrostLLMUsage, rawUsage string, existingRead int) (readTokens, writeTokens int) {
	readTokens = existingRead
	if usage == nil && rawUsage != "" {
		var parsed schemas.BifrostLLMUsage
		if sonic.UnmarshalString(rawUsage, &parsed) == nil {
			usage = &parsed
		}
	}
	if usage != nil && usage.PromptTokensDetails != nil {
		if readTokens == 0 {
			readTokens = usage.PromptTokensDetails.CachedReadTokens
		}
		writeTokens = usage.PromptTokensDetails.CachedWriteTokens
	}
	return readTokens, writeTokens
}

func extractCacheHitType(cacheDebug *schemas.BifrostCacheMetadata, rawCacheDebug string) *string {
	if cacheDebug == nil && rawCacheDebug != "" {
		var parsed schemas.BifrostCacheMetadata
		if sonic.UnmarshalString(rawCacheDebug, &parsed) == nil {
			cacheDebug = &parsed
		}
	}
	if cacheDebug == nil || cacheDebug.HitType == nil {
		return nil
	}
	hitType := strings.TrimSpace(*cacheDebug.HitType)
	if hitType == "" {
		return nil
	}
	return &hitType
}

func extractErrorMetadata(errDetails *schemas.BifrostError, rawErrDetails string, fallbackHTTPStatus *int) (errType, errCode *string, httpStatus *int) {
	if errDetails == nil && rawErrDetails != "" {
		var parsed schemas.BifrostError
		if sonic.UnmarshalString(rawErrDetails, &parsed) == nil {
			errDetails = &parsed
		}
	}
	if errDetails != nil {
		if errDetails.Error != nil {
			if errDetails.Error.Type != nil && *errDetails.Error.Type != "" {
				v := *errDetails.Error.Type
				errType = &v
			}
			if errDetails.Error.Code != nil && *errDetails.Error.Code != "" {
				v := *errDetails.Error.Code
				errCode = &v
			}
		}
		if errDetails.StatusCode != nil {
			v := *errDetails.StatusCode
			httpStatus = &v
		}
	}
	if httpStatus == nil && fallbackHTTPStatus != nil && *fallbackHTTPStatus > 0 {
		v := *fallbackHTTPStatus
		httpStatus = &v
	}
	return errType, errCode, httpStatus
}

func extractGuardrailMetadata(gd *schemas.BifrostGuardrailMetadata, rawGD string, errType *string) (outcome, rulesJSON, actionsJSON *string) {
	if gd == nil && rawGD != "" {
		var parsed schemas.BifrostGuardrailMetadata
		if sonic.UnmarshalString(rawGD, &parsed) == nil {
			gd = &parsed
		}
	}
	isBlocked := errType != nil && *errType == guardrailInterventionErrorType
	isDetected := false
	var rules []string
	var actions []string
	if gd != nil {
		if len(gd.Interventions) > 0 {
			isBlocked = true
		}
		if len(gd.Detections) > 0 {
			isDetected = true
		}
		if len(gd.JudgeCalls) > 0 {
			rules = make([]string, 0, len(gd.JudgeCalls))
			actions = make([]string, 0, len(gd.JudgeCalls))
			for _, jc := range gd.JudgeCalls {
				if jc.RuleName != "" {
					rules = append(rules, jc.RuleName)
				}
				if jc.Action != "" {
					actions = append(actions, jc.Action)
				}
			}
		}
	}
	switch {
	case isBlocked && isDetected:
		v := GuardrailOutcomeBlocked + "," + GuardrailOutcomeDetected
		outcome = &v
	case isBlocked:
		v := GuardrailOutcomeBlocked
		outcome = &v
	case isDetected:
		v := GuardrailOutcomeDetected
		outcome = &v
	}
	rulesJSON = marshalStringSliceJSON(rules)
	actionsJSON = marshalStringSliceJSON(actions)
	return outcome, rulesJSON, actionsJSON
}

func extractIsBatchEcho(batchDebug *schemas.BifrostBatchDebug, rawBatchDebug string) bool {
	if batchDebug != nil && batchDebug.Accounting != nil && batchDebug.Accounting.Echo {
		return true
	}
	if rawBatchDebug != "" && strings.Contains(rawBatchDebug, `"echo":true`) {
		var parsed schemas.BifrostBatchDebug
		if sonic.UnmarshalString(rawBatchDebug, &parsed) == nil {
			return parsed.Accounting != nil && parsed.Accounting.Echo
		}
		return true
	}
	return false
}

// NewLLMStatRecordFromLog constructs a permanent statistical metadata record
// from a General LLM Log entry without retaining any request/response payload.
func NewLLMStatRecordFromLog(entry *Log) *LLMStatRecord {
	if entry == nil || entry.ID == "" {
		return nil
	}
	if entry.preExtractedStatRecord != nil {
		return entry.preExtractedStatRecord
	}

	ts := entry.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	createdAt := entry.CreatedAt
	if createdAt.IsZero() {
		createdAt = ts
	}

	promptTokens := entry.PromptTokens
	completionTokens := entry.CompletionTokens
	totalTokens := entry.TotalTokens
	if entry.TokenUsageParsed != nil {
		if promptTokens == 0 {
			promptTokens = entry.TokenUsageParsed.PromptTokens
		}
		if completionTokens == 0 {
			completionTokens = entry.TokenUsageParsed.CompletionTokens
		}
		if totalTokens == 0 {
			totalTokens = entry.TokenUsageParsed.TotalTokens
		}
	}
	cachedRead, cachedWrite := extractCachedTokens(entry.TokenUsageParsed, entry.TokenUsage, entry.CachedReadTokens)

	inputCost := entry.InputCost
	outputCost := entry.OutputCost
	additionalCost := entry.AdditionalCost
	if inputCost == 0 && outputCost == 0 && additionalCost == 0 {
		if entry.CostBreakdown != nil {
			inputCost = entry.CostBreakdown.InputCost
			outputCost = entry.CostBreakdown.OutputCost
			additionalCost = entry.CostBreakdown.AdditionalCost
		} else if entry.TokenUsageParsed != nil && entry.TokenUsageParsed.Cost != nil {
			inputCost = entry.TokenUsageParsed.Cost.InputCost
			outputCost = entry.TokenUsageParsed.Cost.OutputCost
			additionalCost = entry.TokenUsageParsed.Cost.AdditionalCost
		}
		if inputCost == 0 && outputCost == 0 && additionalCost == 0 && entry.Cost != nil && *entry.Cost > 0 {
			inputCost = *entry.Cost
		}
	}

	routingEngines := cloneStringPtr(entry.RoutingEnginesUsedStr)
	if routingEngines == nil && len(entry.RoutingEnginesUsed) > 0 {
		s := strings.Join(entry.RoutingEnginesUsed, ",")
		routingEngines = nonEmptyStringPtr(s)
	}
	toolCallNames := cloneStringPtr(entry.ToolCallNamesStr)
	if toolCallNames == nil && len(entry.ToolCallNames) > 0 {
		toolCallNames = nonEmptyStringPtr(joinToolCallNames(entry.ToolCallNames))
	}

	teamIDs := cloneStringPtr(entry.TeamIDs)
	if teamIDs == nil {
		teamIDs = marshalStringSliceJSON(entry.TeamIDsParsed)
	}
	teamNames := cloneStringPtr(entry.TeamNames)
	if teamNames == nil {
		teamNames = marshalStringSliceJSON(entry.TeamNamesParsed)
	}
	customerIDs := cloneStringPtr(entry.CustomerIDs)
	if customerIDs == nil {
		customerIDs = marshalStringSliceJSON(entry.CustomerIDsParsed)
	}
	customerNames := cloneStringPtr(entry.CustomerNames)
	if customerNames == nil {
		customerNames = marshalStringSliceJSON(entry.CustomerNamesParsed)
	}
	buIDs := cloneStringPtr(entry.BusinessUnitIDs)
	if buIDs == nil {
		buIDs = marshalStringSliceJSON(entry.BusinessUnitIDsParsed)
	}
	buNames := cloneStringPtr(entry.BusinessUnitNames)
	if buNames == nil {
		buNames = marshalStringSliceJSON(entry.BusinessUnitNamesParsed)
	}

	cacheHitType := extractCacheHitType(entry.CacheDebugParsed, entry.CacheDebug)
	errType, errCode, httpStatus := extractErrorMetadata(entry.ErrorDetailsParsed, entry.ErrorDetails, nil)
	guardrailOutcome, guardrailRules, guardrailActions := extractGuardrailMetadata(entry.GuardrailDebugParsed, entry.GuardrailDebug, errType)

	return &LLMStatRecord{
		Source:                DashboardSourceGeneral,
		ID:                    entry.ID,
		Timestamp:             ts,
		CreatedAt:             createdAt,
		ParentRequestID:       cloneStringPtr(entry.ParentRequestID),
		FallbackIndex:         entry.FallbackIndex,
		SessionID:             cloneStringPtr(entry.SessionID),
		AgentCorrelationID:    cloneStringPtr(entry.AgentCorrelationID),
		ObjectType:            entry.Object,
		IsPassthrough:         entry.IsPassthrough,
		Status:                entry.Status,
		StopReason:            cloneStringPtr(entry.StopReason),
		Provider:              entry.Provider,
		Model:                 entry.Model,
		CanonicalModelName:    cloneStringPtr(entry.CanonicalModelName),
		Alias:                 cloneStringPtr(entry.Alias),
		Stream:                entry.Stream,
		Latency:               cloneFloat64Ptr(entry.Latency),
		UpstreamLatency:       cloneFloat64Ptr(entry.UpstreamLatency),
		OverheadLatency:       cloneFloat64Ptr(entry.OverheadLatency),
		PromptTokens:          promptTokens,
		CompletionTokens:      completionTokens,
		TotalTokens:           totalTokens,
		CachedReadTokens:      cachedRead,
		CachedWriteTokens:     cachedWrite,
		Cost:                  cloneFloat64Ptr(entry.Cost),
		InputCost:             inputCost,
		OutputCost:            outputCost,
		AdditionalCost:        additionalCost,
		IsBatchEcho:           extractIsBatchEcho(entry.BatchDebugParsed, entry.BatchDebug),
		SelectedKeyID:         nonEmptyStringPtr(entry.SelectedKeyID),
		SelectedKeyName:       nonEmptyStringPtr(entry.SelectedKeyName),
		VirtualKeyID:          cloneStringPtr(entry.VirtualKeyID),
		VirtualKeyName:        cloneStringPtr(entry.VirtualKeyName),
		RoutingRuleID:         cloneStringPtr(entry.RoutingRuleID),
		RoutingRuleName:       cloneStringPtr(entry.RoutingRuleName),
		ModelRouterID:         cloneStringPtr(entry.ModelRouterID),
		ModelRouterName:       cloneStringPtr(entry.ModelRouterName),
		RoutingEnginesUsedStr: routingEngines,
		ToolCallNamesStr:      toolCallNames,
		ComplexityTier:        cloneStringPtr(entry.ComplexityTier),
		ComplexityMechanism:   cloneStringPtr(entry.ComplexityMechanism),
		UserID:                cloneStringPtr(entry.UserID),
		UserName:              cloneStringPtr(entry.UserName),
		TeamID:                cloneStringPtr(entry.TeamID),
		TeamName:              cloneStringPtr(entry.TeamName),
		TeamIDs:               teamIDs,
		TeamNames:             teamNames,
		CustomerID:            cloneStringPtr(entry.CustomerID),
		CustomerName:          cloneStringSliceFirst(entry.CustomerName),
		CustomerIDs:           customerIDs,
		CustomerNames:         customerNames,
		BusinessUnitID:        cloneStringPtr(entry.BusinessUnitID),
		BusinessUnitName:      cloneStringPtr(entry.BusinessUnitName),
		BusinessUnitIDs:       buIDs,
		BusinessUnitNames:     buNames,
		ProjectID:             cloneStringPtr(entry.ProjectID),
		ProjectName:           cloneStringPtr(entry.ProjectName),
		App:                   cloneStringPtr(entry.App),
		UserAgent:             cloneStringPtr(entry.UserAgent),
		CacheHitType:          cacheHitType,
		ErrorType:             errType,
		ErrorCode:             errCode,
		HTTPStatusCode:        httpStatus,
		GuardrailOutcome:      guardrailOutcome,
		GuardrailRules:        guardrailRules,
		GuardrailActions:      guardrailActions,
		Metadata:              sanitizeStatMetadataJSON(entry.MetadataParsed, entry.Metadata),
	}
}

func cloneStringSliceFirst(s *string) *string {
	return cloneStringPtr(s)
}

// NewLLMStatRecordFromProxyLog constructs a permanent statistical metadata
// record from a ProxyLog entry if and only if IsProxyDashboardInference(entry)
// is true; otherwise returns nil.
func NewLLMStatRecordFromProxyLog(entry *ProxyLog) *LLMStatRecord {
	if !IsProxyDashboardInference(entry) || entry.ID == "" {
		return nil
	}
	if entry.preExtractedStatRecord != nil {
		return entry.preExtractedStatRecord
	}

	ts := entry.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	createdAt := entry.CreatedAt
	if createdAt.IsZero() {
		createdAt = ts
	}

	promptTokens := entry.PromptTokens
	completionTokens := entry.CompletionTokens
	totalTokens := entry.TotalTokens
	if entry.TokenUsageParsed != nil {
		if promptTokens == 0 {
			promptTokens = entry.TokenUsageParsed.PromptTokens
		}
		if completionTokens == 0 {
			completionTokens = entry.TokenUsageParsed.CompletionTokens
		}
		if totalTokens == 0 {
			totalTokens = entry.TokenUsageParsed.TotalTokens
		}
	}
	cachedRead, cachedWrite := extractCachedTokens(entry.TokenUsageParsed, entry.TokenUsage, entry.CachedReadTokens)

	inputCost := entry.InputCost
	outputCost := entry.OutputCost
	additionalCost := entry.AdditionalCost
	if inputCost == 0 && outputCost == 0 && additionalCost == 0 {
		if entry.CostBreakdown != nil {
			inputCost = entry.CostBreakdown.InputCost
			outputCost = entry.CostBreakdown.OutputCost
			additionalCost = entry.CostBreakdown.AdditionalCost
		} else if entry.TokenUsageParsed != nil && entry.TokenUsageParsed.Cost != nil {
			inputCost = entry.TokenUsageParsed.Cost.InputCost
			outputCost = entry.TokenUsageParsed.Cost.OutputCost
			additionalCost = entry.TokenUsageParsed.Cost.AdditionalCost
		}
		if inputCost == 0 && outputCost == 0 && additionalCost == 0 && entry.Cost != nil && *entry.Cost > 0 {
			inputCost = *entry.Cost
		}
	}

	routingEngines := cloneStringPtr(entry.RoutingEnginesUsedStr)
	if routingEngines == nil && len(entry.RoutingEnginesUsed) > 0 {
		s := strings.Join(entry.RoutingEnginesUsed, ",")
		routingEngines = nonEmptyStringPtr(s)
	}
	toolCallNames := cloneStringPtr(entry.ToolCallNamesStr)
	if toolCallNames == nil && len(entry.ToolCallNames) > 0 {
		toolCallNames = nonEmptyStringPtr(joinToolCallNames(entry.ToolCallNames))
	}

	var fallbackStatus *int
	if entry.StatusCode > 0 && (entry.Status == "error" || entry.Status == "cancelled" || entry.Status == "blocked") {
		sc := entry.StatusCode
		fallbackStatus = &sc
	}
	cacheHitType := extractCacheHitType(entry.CacheDebugParsed, entry.CacheDebug)
	errType, errCode, httpStatus := extractErrorMetadata(entry.ErrorDetailsParsed, entry.ErrorDetails, fallbackStatus)
	guardrailOutcome, guardrailRules, guardrailActions := extractGuardrailMetadata(entry.GuardrailDebugParsed, entry.GuardrailDebug, errType)

	var rawMetaPtr *string
	if entry.Metadata != "" {
		m := entry.Metadata
		rawMetaPtr = &m
	}

	return &LLMStatRecord{
		Source:                DashboardSourceProxy,
		ID:                    entry.ID,
		Timestamp:             ts,
		CreatedAt:             createdAt,
		ParentRequestID:       cloneStringPtr(entry.ParentRequestID),
		FallbackIndex:         entry.FallbackIndex,
		SessionID:             cloneStringPtr(entry.SessionID),
		AgentCorrelationID:    cloneStringPtr(entry.AgentCorrelationID),
		ObjectType:            entry.ObjectType,
		IsPassthrough:         entry.IsPassthrough,
		Status:                entry.Status,
		StopReason:            cloneStringPtr(entry.StopReason),
		Provider:              entry.Provider,
		Model:                 entry.Model,
		Alias:                 cloneStringPtr(entry.Alias),
		Stream:                entry.Stream,
		Latency:               cloneFloat64Ptr(entry.Latency),
		UpstreamLatency:       cloneFloat64Ptr(entry.UpstreamLatency),
		OverheadLatency:       cloneFloat64Ptr(entry.OverheadLatency),
		PromptTokens:          promptTokens,
		CompletionTokens:      completionTokens,
		TotalTokens:           totalTokens,
		CachedReadTokens:      cachedRead,
		CachedWriteTokens:     cachedWrite,
		Cost:                  cloneFloat64Ptr(entry.Cost),
		InputCost:             inputCost,
		OutputCost:            outputCost,
		AdditionalCost:        additionalCost,
		SelectedKeyID:         cloneStringPtr(entry.SelectedKeyID),
		SelectedKeyName:       cloneStringPtr(entry.SelectedKeyName),
		VirtualKeyID:          cloneStringPtr(entry.VirtualKeyID),
		VirtualKeyName:        cloneStringPtr(entry.VirtualKeyName),
		RoutingRuleID:         cloneStringPtr(entry.RoutingRuleID),
		RoutingRuleName:       cloneStringPtr(entry.RoutingRuleName),
		ModelRouterID:         cloneStringPtr(entry.ModelRouterID),
		ModelRouterName:       cloneStringPtr(entry.ModelRouterName),
		RoutingEnginesUsedStr: routingEngines,
		ToolCallNamesStr:      toolCallNames,
		ComplexityTier:        cloneStringPtr(entry.ComplexityTier),
		ComplexityMechanism:   cloneStringPtr(entry.ComplexityMechanism),
		App:                   cloneStringPtr(entry.App),
		UserAgent:             cloneStringPtr(entry.UserAgent),
		CacheHitType:          cacheHitType,
		ErrorType:             errType,
		ErrorCode:             errCode,
		HTTPStatusCode:        httpStatus,
		GuardrailOutcome:      guardrailOutcome,
		GuardrailRules:        guardrailRules,
		GuardrailActions:      guardrailActions,
		Metadata:              sanitizeStatMetadataJSON(entry.MetadataParsed, rawMetaPtr),
	}
}

// extractMetadataKeysFromJSONRows parses distinct non-system metadata keys and
// values from serialized metadata JSON rows and applies optional substring filtering.
func extractMetadataKeysFromJSONRows(rows []string, query string, maxPerKey int) map[string][]string {
	keyValues := make(map[string]map[string]struct{})
	for _, raw := range rows {
		if raw == "" || raw == "{}" {
			continue
		}
		var parsed map[string]interface{}
		if err := sonic.UnmarshalString(raw, &parsed); err != nil {
			continue
		}
		for key, val := range parsed {
			if isMetadataSystemKey(key) || !isValidMetadataKey(key) || val == nil {
				continue
			}
			if _, ok := keyValues[key]; !ok {
				keyValues[key] = make(map[string]struct{})
			}
			if maxPerKey > 0 && len(keyValues[key]) >= maxPerKey {
				continue
			}
			var strVal string
			switch v := val.(type) {
			case string:
				strVal = strings.TrimSpace(v)
			case float64, int, int64, bool:
				strVal = strings.TrimSpace(fmt.Sprint(v))
			default:
				continue
			}
			if strVal != "" {
				keyValues[key][strVal] = struct{}{}
			}
		}
	}

	if query != "" {
		lowerQ := strings.ToLower(strings.TrimSpace(query))
		filtered := make(map[string]map[string]struct{})
		for key, vals := range keyValues {
			if strings.Contains(strings.ToLower(key), lowerQ) {
				filtered[key] = vals
				continue
			}
			matchedVals := make(map[string]struct{})
			for v := range vals {
				if strings.Contains(strings.ToLower(v), lowerQ) {
					matchedVals[v] = struct{}{}
				}
			}
			if len(matchedVals) > 0 {
				filtered[key] = matchedVals
			}
		}
		keyValues = filtered
	}

	result := make(map[string][]string, len(keyValues))
	for key, vals := range keyValues {
		list := make([]string, 0, len(vals))
		for v := range vals {
			list = append(list, v)
		}
		sort.Strings(list)
		result[key] = list
	}
	return result
}
