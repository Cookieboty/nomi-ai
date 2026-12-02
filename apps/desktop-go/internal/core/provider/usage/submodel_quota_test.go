package usage

import (
	"encoding/json"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestParseClaudeUsageResultSubModelPools(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{
		"local_command": "usage",
		"result": "Current session: 25% used · Resets 4pm\n" +
			"Current week (all models): 48% used\n" +
			"Current week (Sonnet only): 61% used\n" +
			"Current week (Opus only): 15% used",
	})
	parsed := ParseClaudeUsageResult(string(raw), 1_700_000_000_000)
	if parsed.Denied || parsed.Unsupported || len(parsed.Windows) != 4 {
		t.Fatalf("unexpected parsed windows: %+v", parsed)
	}
	want := map[string]float64{
		"five_hour":        25,
		"seven_day":        48,
		"seven_day_sonnet": 61,
		"seven_day_opus":   15,
	}
	for _, w := range parsed.Windows {
		if exp, ok := want[w.ID]; !ok || w.UsedPercent != exp {
			t.Fatalf("unexpected window %+v", w)
		}
	}
}

func TestReadClaudeStatuslineSnapshotSubModels(t *testing.T) {
	payload := `{
		"rate_limits": {
			"five_hour": {"used_percentage": 12, "resets_at": 1700003600},
			"seven_day": {"used_percentage": 40, "resets_at": 1700500000},
			"seven_day_sonnet": {"used_percentage": 55, "resets_at": 1700500000},
			"seven_day_opus": {"used_percentage": 8, "resets_at": 1700500000}
		}
	}`
	snap := ParseStatuslineRateLimits(payload, 1_700_000_000_000)
	if snap == nil || len(snap.Windows) != 4 {
		t.Fatalf("expected 4 windows, got %+v", snap)
	}
	if snap.Windows[2].ID != "seven_day_sonnet" || snap.Windows[2].UsedPercent != 55 {
		t.Fatalf("unexpected sonnet window: %+v", snap.Windows[2])
	}
}

func TestMapCodexRateLimitsMultiLimitIDs(t *testing.T) {
	raw, err := util.ParseString(`{
		"rateLimitsByLimitId": {
			"codex": {
				"planType": "pro",
				"primary": {"usedPercent": 20, "windowDurationMins": 300},
				"secondary": {"usedPercent": 35, "windowDurationMins": 10080}
			},
			"gpt-5.3-codex-spark": {
				"primary": {"usedPercent": 64, "windowDurationMins": 300}
			}
		}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	reading, _, ok := MapCodexRateLimits(raw, 1_700_000_000_000, "salt")
	if !ok || reading == nil || len(reading.Windows) != 3 {
		t.Fatalf("expected 3 windows, got ok=%v reading=%+v", ok, reading)
	}
	if reading.Windows[0].ID != "primary" || reading.Windows[1].ID != "secondary" || reading.Windows[2].ID != "gpt-5.3-codex-spark:primary" {
		t.Fatalf("unexpected window IDs: %+v", reading.Windows)
	}
	if reading.Windows[2].UsedPercent != 64 {
		t.Fatalf("unexpected sub-pool percent: %+v", reading.Windows[2])
	}
}
