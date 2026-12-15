package kiro

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/bytedance/sonic"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/valyala/fasthttp"
)

var _ schemas.QuotaInfoProvider = (*KiroProvider)(nil)

// GetKeyQuotaSummary fetches the active Kiro credit usage, bonus pools, and reset
// schedule from AmazonCodeWhispererService.GetUsageLimits.
func (provider *KiroProvider) GetKeyQuotaSummary(
	ctx *schemas.BifrostContext,
	key schemas.Key,
) (*schemas.KeyQuotaSummary, *schemas.BifrostError) {
	creds, bErr := provider.resolveCredentials(ctx, key)
	if bErr != nil {
		return nil, bErr
	}

	limitsResp, bErr := provider.doFetchUsageLimits(ctx, creds)
	if bErr != nil && isUnauthorizedError(bErr) && provider.invalidateAccessToken(key) {
		creds, bErr = provider.resolveCredentials(ctx, key)
		if bErr != nil {
			return nil, bErr
		}
		limitsResp, bErr = provider.doFetchUsageLimits(ctx, creds)
	}
	if bErr != nil {
		return nil, bErr
	}

	return buildKeyQuotaSummary(key.ID, provider.GetProviderKey(), limitsResp, time.Now()), nil
}

// GetModelsQuota fetches per-model quota availability for the given Kiro key.
// Kiro accounts share an account-level credit pool rather than per-model buckets,
// so this validates credentials via GetKeyQuotaSummary and returns its Models map.
func (provider *KiroProvider) GetModelsQuota(
	ctx *schemas.BifrostContext,
	key schemas.Key,
) (map[string]schemas.ModelQuotaInfo, *schemas.BifrostError) {
	summary, bErr := provider.GetKeyQuotaSummary(ctx, key)
	if bErr != nil {
		return nil, bErr
	}
	if summary == nil || len(summary.Models) == 0 {
		return map[string]schemas.ModelQuotaInfo{}, nil
	}
	return summary.Models, nil
}

func (provider *KiroProvider) doFetchUsageLimits(
	ctx *schemas.BifrostContext,
	creds *kiroTokenEntry,
) (*KiroGetUsageLimitsResponse, *schemas.BifrostError) {
	profileARN := strings.TrimSpace(creds.ProfileARN)
	if profileARN == "" {
		profileARN = DefaultProfileARN
	}

	reqBody := KiroGetUsageLimitsRequest{
		ProfileARN:      profileARN,
		Origin:          DefaultOrigin,
		IsEmailRequired: false,
	}
	bodyBytes, err := sonic.Marshal(reqBody)
	if err != nil {
		return nil, newConfigurationError(fmt.Sprintf("kiro: failed to marshal get usage limits request: %v", err))
	}

	req := fasthttp.AcquireRequest()
	resp := fasthttp.AcquireResponse()
	defer fasthttp.ReleaseRequest(req)
	defer fasthttp.ReleaseResponse(resp)

	reqURL := provider.managementBaseURL + "/?profileArn=" + url.QueryEscape(profileARN) + "&origin=" + DefaultOrigin + "&isEmailRequired=false"
	req.SetRequestURI(reqURL)
	req.Header.SetMethod(http.MethodPost)
	SetManagementHeaders(req, creds.AccessToken)
	providerUtils.SetExtraHeaders(ctx, req, provider.networkConfig.ExtraHeaders, nil)
	req.SetBody(bodyBytes)

	timeout := time.Duration(provider.networkConfig.DefaultRequestTimeoutInSeconds) * time.Second
	if timeout <= 0 {
		timeout = oauthHTTPTimeout
	}
	startTime := time.Now()
	if err := provider.client.DoTimeout(req, resp, timeout); err != nil {
		return nil, providerUtils.EnrichError(
			ctx,
			providerUtils.NewBifrostUpstreamConnectionError(schemas.ErrProviderDoRequest, err),
			bodyBytes,
			nil,
			provider.sendBackRawRequest,
			provider.sendBackRawResponse,
			time.Since(startTime),
		)
	}
	latency := time.Since(startTime)

	if resp.StatusCode() != http.StatusOK {
		return nil, providerUtils.EnrichError(
			ctx,
			ParseKiroError(resp, schemas.ListModelsRequest, ""),
			bodyBytes,
			resp.Body(),
			provider.sendBackRawRequest,
			provider.sendBackRawResponse,
			latency,
		)
	}

	var out KiroGetUsageLimitsResponse
	if err := sonic.Unmarshal(resp.Body(), &out); err != nil {
		return nil, providerUtils.NewBifrostOperationError(schemas.ErrProviderResponseUnmarshal, err)
	}
	return &out, nil
}

// buildKeyQuotaSummary converts a Kiro GetUsageLimits response into Bifrost's
// KeyQuotaSummary consumed by the circuit breaker and provider quota APIs.
func buildKeyQuotaSummary(
	keyID string,
	providerKey schemas.ModelProvider,
	resp *KiroGetUsageLimitsResponse,
	now time.Time,
) *schemas.KeyQuotaSummary {
	summary := &schemas.KeyQuotaSummary{
		KeyID:     keyID,
		Provider:  providerKey,
		FetchedAt: now,
	}
	if resp == nil {
		return summary
	}

	groupName := "Kiro Quota"
	if resp.SubscriptionInfo != nil && strings.TrimSpace(resp.SubscriptionInfo.SubscriptionTitle) != "" {
		groupName = strings.TrimSpace(resp.SubscriptionInfo.SubscriptionTitle)
		summary.Description = groupName
	}

	topReset := unixSecondsToTime(resp.NextDateReset)
	buckets := make([]schemas.QuotaBucket, 0, len(resp.UsageBreakdownList))

	for i, item := range resp.UsageBreakdownList {
		resetTime := unixSecondsToTime(item.NextDateReset)
		if resetTime.IsZero() {
			resetTime = topReset
		}

		unitLabel := strings.TrimSpace(item.DisplayNamePlural)
		if unitLabel == "" {
			unitLabel = strings.TrimSpace(item.DisplayName)
		}
		if unitLabel == "" {
			unitLabel = "Credits"
		}

		limit := effectiveLimit(item.UsageLimitWithPrecision, item.UsageLimit)
		used := effectiveUsage(item.CurrentUsageWithPrecision, item.CurrentUsage, item.UsageLimitWithPrecision)
		if limit > 0 {
			bucketID := strings.ToLower(strings.TrimSpace(item.ResourceType))
			if bucketID == "" {
				bucketID = fmt.Sprintf("credit-%d", i)
			}
			displayName := strings.TrimSpace(item.DisplayName)
			if displayName == "" {
				displayName = "Credit"
			}
			buckets = append(buckets, schemas.QuotaBucket{
				BucketID:          bucketID,
				DisplayName:       displayName,
				Window:            "monthly",
				ResetTime:         resetTime,
				Description:       fmt.Sprintf("%.2f / %.2f %s used", used, limit, unitLabel),
				RemainingFraction: remainingFraction(used, limit),
			})
		}

		if trial := item.FreeTrialInfo; trial != nil && isActiveStatus(trial.FreeTrialStatus) {
			tLimit := effectiveLimit(trial.UsageLimitWithPrecision, trial.UsageLimit)
			tUsed := effectiveUsage(trial.CurrentUsageWithPrecision, trial.CurrentUsage, trial.UsageLimitWithPrecision)
			tReset := unixSecondsToTime(trial.FreeTrialExpiry)
			if tLimit > 0 && (tReset.IsZero() || tReset.After(now)) {
				buckets = append(buckets, schemas.QuotaBucket{
					BucketID:          "free_trial",
					DisplayName:       "Free Trial",
					Window:            "trial",
					ResetTime:         tReset,
					Description:       fmt.Sprintf("%.2f / %.2f %s used", tUsed, tLimit, unitLabel),
					RemainingFraction: remainingFraction(tUsed, tLimit),
				})
			}
		}

		for j, bonus := range item.Bonuses {
			if !isActiveStatus(bonus.Status) || bonus.UsageLimit <= 0 {
				continue
			}
			bReset := unixSecondsToTime(bonus.ExpiresAt)
			if !bReset.IsZero() && !bReset.After(now) {
				continue
			}
			bonusID := strings.TrimSpace(bonus.BonusCode)
			if bonusID == "" {
				bonusID = fmt.Sprintf("%d", j)
			}
			bonusName := strings.TrimSpace(bonus.DisplayName)
			if bonusName == "" {
				bonusName = bonusID
			}
			buckets = append(buckets, schemas.QuotaBucket{
				BucketID:          "bonus:" + bonusID,
				DisplayName:       bonusName,
				Window:            "bonus",
				ResetTime:         bReset,
				Description:       fmt.Sprintf("%.2f / %.2f %s used", bonus.CurrentUsage, bonus.UsageLimit, unitLabel),
				RemainingFraction: remainingFraction(bonus.CurrentUsage, bonus.UsageLimit),
			})
		}
	}

	if len(buckets) > 0 {
		summary.Groups = []schemas.QuotaGroup{
			{
				DisplayName: groupName,
				Buckets:     buckets,
			},
		}
	}

	return summary
}

func effectiveLimit(precise, fallback float64) float64 {
	if precise > 0 {
		return precise
	}
	return fallback
}

func effectiveUsage(precise, fallback, preciseLimit float64) float64 {
	if precise > 0 || preciseLimit > 0 {
		return precise
	}
	return fallback
}

func remainingFraction(used, limit float64) float64 {
	if limit <= 0 {
		return 0
	}
	rem := (limit - used) / limit
	if rem < 0 {
		return 0
	}
	if rem > 1 {
		return 1
	}
	return rem
}

func unixSecondsToTime(sec float64) time.Time {
	if sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		return time.Time{}
	}
	whole, frac := math.Modf(sec)
	return time.Unix(int64(whole), int64(frac*1e9)).UTC()
}

func isActiveStatus(status string) bool {
	s := strings.TrimSpace(status)
	return s == "" || strings.EqualFold(s, "ACTIVE")
}
