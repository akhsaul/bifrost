package geminiweb

import (
	"testing"
	"time"

	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

func TestBuildKeyQuotaSummary_SharedPoolsAndExhaustion(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	reset5h := now.Add(2 * time.Hour)
	resetWeekly := now.Add(48 * time.Hour)
	used100 := 100.0
	used25 := 25.0

	models := []gemini.ModelInfo{
		{ModelName: "gemini-4-hydrogen", DisplayName: "4 Hydrogen"},
		{ModelName: "gemini-4-neon", DisplayName: "4 Neon"},
	}
	rawBuckets := []gemini.QuotaBucket{
		{
			ID:              "5h",
			Label:           "5h Window",
			UsagePercentage: &used100,
			Total:           2400,
			Remaining:       0,
			ResetAt:         reset5h.Format(time.RFC3339),
		},
		{
			ID:              "weekly",
			Label:           "Weekly",
			UsagePercentage: &used25,
			Total:           48384,
			Remaining:       36288,
			ResetAt:         resetWeekly.Format(time.RFC3339),
		},
		{
			ID:        "sub:gemini-4-neon",
			Label:     "Synthetic cooldown",
			Total:     1,
			Remaining: 0,
			ResetAt:   now.Add(10 * time.Minute).Format(time.RFC3339),
			Synthetic: true,
		},
	}

	summary := buildKeyQuotaSummary("key-1", schemas.GeminiWeb, models, rawBuckets, now)
	if summary.KeyID != "key-1" || summary.Provider != schemas.GeminiWeb {
		t.Fatalf("unexpected summary identity: %+v", summary)
	}
	if len(summary.Groups) != 1 || len(summary.Groups[0].Buckets) != 2 {
		t.Fatalf("expected 1 group with 2 non-synthetic buckets, got %+v", summary.Groups)
	}
	if summary.Groups[0].Buckets[0].Window != "5h" || summary.Groups[0].Buckets[1].Window != "weekly" {
		t.Fatalf("unexpected bucket windows: %+v", summary.Groups[0].Buckets)
	}
	if summary.Groups[0].Buckets[0].UsageLabel != "0/2400 remaining" || summary.Groups[0].Buckets[0].Description != "" {
		t.Fatalf("unexpected bucket usage_label/description: %+v", summary.Groups[0].Buckets[0])
	}

	for _, id := range []string{"gemini-4-hydrogen", "gemini-4-neon"} {
		info, ok := summary.Models[id]
		if !ok {
			t.Fatalf("missing model quota for %s", id)
		}
		if !info.IsLimited || info.RemainingFraction != 0 {
			t.Fatalf("expected %s to be limited with 0 remaining, got %+v", id, info)
		}
		if !info.ResetTime.Equal(reset5h) {
			t.Fatalf("expected reset time %v for %s, got %v", reset5h, id, info.ResetTime)
		}
		if info.ResetAfter != 2*time.Hour {
			t.Fatalf("expected resetAfter 2h for %s, got %v", id, info.ResetAfter)
		}
	}
}

func TestBuildKeyQuotaSummary_TierSpecificBuckets(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	resetPro := now.Add(3 * time.Hour)

	models := []gemini.ModelInfo{
		{ModelName: "gemini-4-hydrogen", DisplayName: "4 Hydrogen"},
		{ModelName: "gemini-4-carbon", DisplayName: "4 Carbon"},
	}
	rawBuckets := []gemini.QuotaBucket{
		{
			ID:        "1-4-1",
			Label:     "Gemini Pro",
			Total:     100,
			Remaining: 0,
			ResetAt:   resetPro.Format(time.RFC3339),
		},
		{
			ID:        "1-11-1",
			Label:     "Gemini Flash",
			Total:     100,
			Remaining: 80,
			ResetAt:   now.Add(1 * time.Hour).Format(time.RFC3339),
		},
	}

	summary := buildKeyQuotaSummary("key-2", schemas.GeminiWeb, models, rawBuckets, now)

	flash := summary.Models["gemini-4-hydrogen"]
	if flash.IsLimited || flash.RemainingFraction != 0.8 {
		t.Fatalf("expected flash model healthy at 0.8, got %+v", flash)
	}

	pro := summary.Models["gemini-4-carbon"]
	if !pro.IsLimited || pro.RemainingFraction != 0 || !pro.ResetTime.Equal(resetPro) {
		t.Fatalf("expected pro model exhausted until %v, got %+v", resetPro, pro)
	}
}

func TestBuildKeyQuotaSummary_ExpiredResetTreatedAsRecovered(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	models := []gemini.ModelInfo{{ModelName: "gemini-4-neon", DisplayName: "4 Neon"}}
	rawBuckets := []gemini.QuotaBucket{
		{
			ID:        "5h",
			Label:     "5h Window",
			Total:     2400,
			Remaining: 0,
			ResetAt:   now.Add(-5 * time.Minute).Format(time.RFC3339),
		},
	}

	summary := buildKeyQuotaSummary("key-3", schemas.GeminiWeb, models, rawBuckets, now)
	info := summary.Models["gemini-4-neon"]
	if info.IsLimited || info.RemainingFraction != 1.0 {
		t.Fatalf("expected expired window to be recovered (1.0), got %+v", info)
	}
}

func BenchmarkBuildKeyQuotaSummary(b *testing.B) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	used := 40.0
	models := []gemini.ModelInfo{
		{ModelName: "gemini-4-hydrogen", DisplayName: "4 Hydrogen"},
		{ModelName: "gemini-4-carbon", DisplayName: "4 Carbon"},
		{ModelName: "gemini-4-neon", DisplayName: "4 Neon"},
	}
	rawBuckets := []gemini.QuotaBucket{
		{ID: "5h", Label: "5h Window", UsagePercentage: &used, Total: 2400, Remaining: 1440, ResetAt: now.Add(2 * time.Hour).Format(time.RFC3339)},
		{ID: "weekly", Label: "Weekly", UsagePercentage: &used, Total: 48384, Remaining: 29030, ResetAt: now.Add(48 * time.Hour).Format(time.RFC3339)},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = buildKeyQuotaSummary("key-bench", schemas.GeminiWeb, models, rawBuckets, now)
	}
}
