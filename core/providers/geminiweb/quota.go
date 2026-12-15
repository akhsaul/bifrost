package geminiweb

import (
	"fmt"
	"strings"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

var _ schemas.QuotaInfoProvider = (*GeminiWebProvider)(nil)

// GetKeyQuotaSummary fetches the active Gemini Web quota windows (5h rolling,
// weekly credit pool, or per-tier qpEbW buckets) and per-model quota status
// for the given Google session key.
func (provider *GeminiWebProvider) GetKeyQuotaSummary(
	ctx *schemas.BifrostContext,
	key schemas.Key,
) (*schemas.KeyQuotaSummary, *schemas.BifrostError) {
	client, err := provider.manager.getClient(key)
	if err != nil {
		return nil, toBifrostError(err, schemas.ListModelsRequest, "")
	}

	// AvailableModels validates/bootstraps the session (surfacing 401/403 auth or
	// account-ban errors to the circuit breaker) and returns the cached live catalog.
	avail, err := client.AvailableModels(ctx, false)
	if err != nil {
		return nil, toBifrostError(err, schemas.ListModelsRequest, "")
	}

	rawBuckets := client.GetQuota(ctx)
	now := time.Now()
	return buildKeyQuotaSummary(key.ID, provider.GetProviderKey(), avail.Models, rawBuckets, now), nil
}

// GetModelsQuota fetches per-model quota availability for the given Google session key.
func (provider *GeminiWebProvider) GetModelsQuota(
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

// buildKeyQuotaSummary converts Gemini Web quota buckets and live models into
// Bifrost's KeyQuotaSummary consumed by the circuit breaker and provider APIs.
func buildKeyQuotaSummary(
	keyID string,
	providerKey schemas.ModelProvider,
	models []gemini.ModelInfo,
	rawBuckets []gemini.QuotaBucket,
	now time.Time,
) *schemas.KeyQuotaSummary {
	buckets := toSchemasQuotaBuckets(rawBuckets, now)
	var groups []schemas.QuotaGroup
	if len(buckets) > 0 {
		groups = []schemas.QuotaGroup{
			{
				DisplayName: "Gemini Web Quota",
				Buckets:     buckets,
			},
		}
	}

	return &schemas.KeyQuotaSummary{
		KeyID:     keyID,
		Provider:  providerKey,
		Groups:    groups,
		Models:    buildModelsQuota(models, buckets, now),
		FetchedAt: now,
	}
}

func toSchemasQuotaBuckets(raw []gemini.QuotaBucket, now time.Time) []schemas.QuotaBucket {
	if len(raw) == 0 {
		return nil
	}
	out := make([]schemas.QuotaBucket, 0, len(raw))
	for _, b := range raw {
		if b.Synthetic || strings.HasPrefix(b.ID, "sub:") {
			continue
		}
		var resetTime time.Time
		if b.ResetAt != "" {
			if t, err := time.Parse(time.RFC3339, b.ResetAt); err == nil {
				resetTime = t
			}
		}

		rem := bucketRemainingFraction(b)
		// A window whose ResetAt is already in the past has rolled over.
		if !resetTime.IsZero() && !resetTime.After(now) {
			rem = 1.0
			resetTime = time.Time{}
		}

		displayName := strings.TrimSpace(b.Label)
		if displayName == "" {
			displayName = b.ID
		}

		var usageLabel string
		switch {
		case b.Unlimited:
			usageLabel = "unlimited"
		case b.Total > 0:
			usageLabel = fmt.Sprintf("%d/%d remaining", b.Remaining, b.Total)
		case b.UsagePercentage != nil:
			usageLabel = fmt.Sprintf("%.0f%% used", clampRange(*b.UsagePercentage, 0, 100))
		}

		out = append(out, schemas.QuotaBucket{
			BucketID:          b.ID,
			DisplayName:       displayName,
			Window:            bucketWindow(b),
			ResetTime:         resetTime,
			UsageLabel:        usageLabel,
			RemainingFraction: rem,
		})
	}
	return out
}

func buildModelsQuota(
	models []gemini.ModelInfo,
	buckets []schemas.QuotaBucket,
	now time.Time,
) map[string]schemas.ModelQuotaInfo {
	if len(models) == 0 {
		return nil
	}

	out := make(map[string]schemas.ModelQuotaInfo, len(models))
	for _, m := range models {
		modelID := strings.TrimSpace(m.ModelName)
		if modelID == "" {
			continue
		}
		displayName := strings.TrimSpace(m.DisplayName)
		if displayName == "" {
			displayName = modelID
		}

		rem, resetTime, limited := evaluateModelQuota(modelID, buckets)
		var resetAfter time.Duration
		if !resetTime.IsZero() {
			if diff := resetTime.Sub(now); diff > 0 {
				resetAfter = diff
			}
		}

		out[modelID] = schemas.ModelQuotaInfo{
			Model:             modelID,
			DisplayName:       displayName,
			RemainingFraction: rem,
			ResetTime:         resetTime,
			ResetAfter:        resetAfter,
			IsLimited:         limited,
		}
	}
	return out
}

// evaluateModelQuota determines the effective remaining fraction and reset time
// for modelID across active Gemini Web quota buckets. Shared credit pools
// ("5h", "weekly") apply to all models; tier-specific qpEbW buckets ("Gemini Flash"
// vs "Gemini Pro") apply to matching model families when present.
func evaluateModelQuota(modelID string, buckets []schemas.QuotaBucket) (remaining float64, resetTime time.Time, limited bool) {
	if len(buckets) == 0 {
		return 1.0, time.Time{}, false
	}

	relevant := matchingBucketsForModel(modelID, buckets)
	if len(relevant) == 0 {
		relevant = buckets
	}

	remaining = 1.0
	var earliestReset time.Time
	var latestExhaustedReset time.Time

	for _, b := range relevant {
		if b.RemainingFraction < remaining {
			remaining = b.RemainingFraction
		}
		if b.RemainingFraction <= 0 {
			limited = true
			if b.ResetTime.After(latestExhaustedReset) {
				latestExhaustedReset = b.ResetTime
			}
		} else if !b.ResetTime.IsZero() && (earliestReset.IsZero() || b.ResetTime.Before(earliestReset)) {
			earliestReset = b.ResetTime
		}
	}

	if limited {
		resetTime = latestExhaustedReset
	} else {
		resetTime = earliestReset
	}
	return remaining, resetTime, limited
}

func matchingBucketsForModel(modelID string, buckets []schemas.QuotaBucket) []schemas.QuotaBucket {
	isFlashModel := isFlashTierModel(modelID)
	var matched []schemas.QuotaBucket
	for _, b := range buckets {
		id := strings.ToLower(b.BucketID)
		name := strings.ToLower(b.DisplayName)
		switch {
		case id == "5h" || id == "weekly":
			matched = append(matched, b)
		case strings.Contains(name, "flash"):
			if isFlashModel {
				matched = append(matched, b)
			}
		case strings.Contains(name, "pro"):
			if !isFlashModel {
				matched = append(matched, b)
			}
		default:
			matched = append(matched, b)
		}
	}
	return matched
}

func isFlashTierModel(modelID string) bool {
	lower := strings.ToLower(modelID)
	return strings.Contains(lower, "flash") ||
		strings.Contains(lower, "hydrogen") ||
		strings.Contains(lower, "lite")
}

func bucketRemainingFraction(b gemini.QuotaBucket) float64 {
	if b.Unlimited {
		return 1.0
	}
	if b.Total > 0 {
		return clampRange(float64(b.Remaining)/float64(b.Total), 0, 1)
	}
	if b.UsagePercentage != nil {
		return clampRange(1.0-(*b.UsagePercentage/100.0), 0, 1)
	}
	return 1.0
}

func bucketWindow(b gemini.QuotaBucket) string {
	id := strings.ToLower(strings.TrimSpace(b.ID))
	label := strings.ToLower(strings.TrimSpace(b.Label))
	switch {
	case id == "5h" || strings.Contains(label, "5h"):
		return "5h"
	case id == "weekly" || strings.Contains(label, "week") || b.Total > 5000:
		return "weekly"
	default:
		return "rolling"
	}
}

func clampRange(v, minVal, maxVal float64) float64 {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}
