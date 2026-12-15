package kiro

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bytedance/sonic"
	"github.com/maximhq/bifrost/core/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildKeyQuotaSummary_CreditsAndActiveBonus(t *testing.T) {
	now := time.Date(2026, 11, 20, 6, 40, 0, 0, time.UTC)
	resetEpoch := float64(now.Add(10 * 24 * time.Hour).Unix())
	bonusExpiry := float64(now.Add(30 * 24 * time.Hour).Unix())
	expiredBonus := float64(now.Add(-24 * time.Hour).Unix())

	resp := &KiroGetUsageLimitsResponse{
		NextDateReset: resetEpoch,
		SubscriptionInfo: &struct {
			OverageCapability string `json:"overageCapability,omitempty"`
			SubscriptionTitle string `json:"subscriptionTitle"`
			Type              string `json:"type"`
			UpgradeCapability string `json:"upgradeCapability,omitempty"`
		}{
			SubscriptionTitle: "KIRO FREE",
			Type:              "Q_DEVELOPER_STANDALONE_FREE",
		},
		UsageBreakdownList: []KiroUsageBreakdown{
			{
				ResourceType:              "CREDIT",
				DisplayName:               "Credit",
				DisplayNamePlural:         "Credits",
				CurrentUsage:              10,
				CurrentUsageWithPrecision: 12.5,
				UsageLimit:                50,
				UsageLimitWithPrecision:   50.0,
				NextDateReset:             resetEpoch,
				Bonuses: []KiroUsageBonus{
					{
						BonusCode:    "kiroween-20-26",
						DisplayName:  "kiroween-20-26",
						CurrentUsage: 100.0,
						UsageLimit:   4000.0,
						Status:       "ACTIVE",
						ExpiresAt:    bonusExpiry,
					},
					{
						BonusCode:    "expired-promo",
						DisplayName:  "expired-promo",
						CurrentUsage: 0,
						UsageLimit:   500,
						Status:       "ACTIVE",
						ExpiresAt:    expiredBonus,
					},
					{
						BonusCode:    "inactive-promo",
						DisplayName:  "inactive-promo",
						CurrentUsage: 0,
						UsageLimit:   500,
						Status:       "EXPIRED",
						ExpiresAt:    bonusExpiry,
					},
				},
			},
		},
	}

	summary := buildKeyQuotaSummary("kiro-key-1", schemas.Kiro, resp, now)
	require.NotNil(t, summary)
	assert.Equal(t, "kiro-key-1", summary.KeyID)
	assert.Equal(t, schemas.Kiro, summary.Provider)
	assert.Equal(t, "KIRO FREE", summary.Description)
	require.Len(t, summary.Groups, 1)
	assert.Equal(t, "KIRO FREE", summary.Groups[0].DisplayName)
	require.Len(t, summary.Groups[0].Buckets, 2)

	credit := summary.Groups[0].Buckets[0]
	assert.Equal(t, "credit", credit.BucketID)
	assert.Equal(t, "Credit", credit.DisplayName)
	assert.Equal(t, "monthly", credit.Window)
	assert.InDelta(t, 0.75, credit.RemainingFraction, 1e-9)
	assert.Equal(t, "12.50 / 50.00 Credits used", credit.UsageLabel)
	assert.Empty(t, credit.Description)
	assert.Equal(t, time.Unix(int64(resetEpoch), 0).UTC(), credit.ResetTime)

	bonus := summary.Groups[0].Buckets[1]
	assert.Equal(t, "bonus:kiroween-20-26", bonus.BucketID)
	assert.Equal(t, "kiroween-20-26", bonus.DisplayName)
	assert.Equal(t, "bonus", bonus.Window)
	assert.InDelta(t, 0.975, bonus.RemainingFraction, 1e-9)
	assert.Equal(t, "100.00 / 4000.00 Credits used", bonus.UsageLabel)
	assert.Empty(t, bonus.Description)
	assert.Equal(t, time.Unix(int64(bonusExpiry), 0).UTC(), bonus.ResetTime)
}

func TestBuildKeyQuotaSummary_ExhaustedAndFreeTrial(t *testing.T) {
	now := time.Date(2026, 11, 20, 6, 40, 0, 0, time.UTC)
	trialExpiry := float64(now.Add(7 * 24 * time.Hour).Unix())

	resp := &KiroGetUsageLimitsResponse{
		UsageBreakdownList: []KiroUsageBreakdown{
			{
				ResourceType:              "CREDIT",
				DisplayName:               "Credit",
				DisplayNamePlural:         "Credits",
				CurrentUsageWithPrecision: 60.0,
				UsageLimitWithPrecision:   50.0,
				FreeTrialInfo: &KiroFreeTrialInfo{
					CurrentUsageWithPrecision: 125.0,
					UsageLimitWithPrecision:   500.0,
					FreeTrialStatus:           "ACTIVE",
					FreeTrialExpiry:           trialExpiry,
				},
			},
		},
	}

	summary := buildKeyQuotaSummary("kiro-key-2", schemas.Kiro, resp, now)
	require.Len(t, summary.Groups, 1)
	assert.Equal(t, "Kiro Quota", summary.Groups[0].DisplayName)
	require.Len(t, summary.Groups[0].Buckets, 2)

	assert.Equal(t, 0.0, summary.Groups[0].Buckets[0].RemainingFraction)
	assert.Equal(t, "free_trial", summary.Groups[0].Buckets[1].BucketID)
	assert.Equal(t, "trial", summary.Groups[0].Buckets[1].Window)
	assert.InDelta(t, 0.75, summary.Groups[0].Buckets[1].RemainingFraction, 1e-9)
}

func TestKiroProvider_GetKeyQuotaSummary_AndRetryOn401(t *testing.T) {
	var usageCalls atomic.Int32
	var refreshCalls atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/refreshToken":
			refreshCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = sonic.ConfigDefault.NewEncoder(w).Encode(KiroOAuthTokenResponse{
				AccessToken:  "fresh-access-token",
				RefreshToken: "rotated-refresh-token",
				ProfileARN:   "arn:aws:codewhisperer:us-east-1:123456789012:profile/TEST",
				ExpiresIn:    3600,
			})
		case r.URL.Path == "/" && r.Header.Get("X-Amz-Target") == TargetGetUsageLimits:
			call := usageCalls.Add(1)
			if call == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"expired token"}`))
				return
			}
			assert.Equal(t, "Bearer fresh-access-token", r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"nextDateReset": 1796083200,
				"subscriptionInfo": {"subscriptionTitle": "KIRO FREE", "type": "Q_DEVELOPER_STANDALONE_FREE"},
				"usageBreakdownList": [{
					"resourceType": "CREDIT",
					"displayName": "Credit",
					"displayNamePlural": "Credits",
					"currentUsage": 5,
					"currentUsageWithPrecision": 5.0,
					"usageLimit": 50,
					"usageLimitWithPrecision": 50.0,
					"nextDateReset": 1796083200
				}]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	provider, err := NewKiroProvider(&schemas.ProviderConfig{
		NetworkConfig: schemas.NetworkConfig{
			BaseURL:                        srv.URL,
			DefaultRequestTimeoutInSeconds: 10,
		},
	}, nil)
	require.NoError(t, err)
	provider.authBaseURL = srv.URL
	provider.managementBaseURL = srv.URL

	key := schemas.Key{
		ID: "kiro-quota-key",
		KiroKeyConfig: &schemas.KiroKeyConfig{
			AccessToken:  *schemas.NewSecretVar("stale-access-token"),
			RefreshToken: *schemas.NewSecretVar("initial-refresh-token"),
			ProfileARN:   *schemas.NewSecretVar("arn:aws:codewhisperer:us-east-1:123456789012:profile/TEST"),
		},
	}

	ctx := schemas.NewBifrostContext(context.Background(), schemas.NoDeadline)
	summary, bErr := provider.GetKeyQuotaSummary(ctx, key)
	require.Nil(t, bErr)
	require.NotNil(t, summary)
	assert.Equal(t, int32(2), usageCalls.Load())
	assert.Equal(t, int32(1), refreshCalls.Load())
	require.Len(t, summary.Groups, 1)
	require.Len(t, summary.Groups[0].Buckets, 1)
	assert.InDelta(t, 0.9, summary.Groups[0].Buckets[0].RemainingFraction, 1e-9)

	modelsQuota, bErr := provider.GetModelsQuota(ctx, key)
	require.Nil(t, bErr)
	assert.Empty(t, modelsQuota)
}

func BenchmarkBuildKeyQuotaSummary(b *testing.B) {
	now := time.Date(2026, 11, 20, 6, 40, 0, 0, time.UTC)
	resetEpoch := float64(now.Add(10 * 24 * time.Hour).Unix())
	resp := &KiroGetUsageLimitsResponse{
		NextDateReset: resetEpoch,
		SubscriptionInfo: &struct {
			OverageCapability string `json:"overageCapability,omitempty"`
			SubscriptionTitle string `json:"subscriptionTitle"`
			Type              string `json:"type"`
			UpgradeCapability string `json:"upgradeCapability,omitempty"`
		}{
			SubscriptionTitle: "KIRO FREE",
			Type:              "Q_DEVELOPER_STANDALONE_FREE",
		},
		UsageBreakdownList: []KiroUsageBreakdown{
			{
				ResourceType:              "CREDIT",
				DisplayName:               "Credit",
				DisplayNamePlural:         "Credits",
				CurrentUsageWithPrecision: 12.5,
				UsageLimitWithPrecision:   50.0,
				NextDateReset:             resetEpoch,
				Bonuses: []KiroUsageBonus{
					{
						BonusCode:    "kiroween-20-26",
						DisplayName:  "kiroween-20-26",
						CurrentUsage: 0.1,
						UsageLimit:   4000.0,
						Status:       "ACTIVE",
						ExpiresAt:    float64(now.Add(30 * 24 * time.Hour).Unix()),
					},
				},
			},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = buildKeyQuotaSummary("kiro-bench", schemas.Kiro, resp, now)
	}
}
