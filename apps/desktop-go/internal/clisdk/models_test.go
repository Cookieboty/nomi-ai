package clisdk

import "testing"

func TestClampEffortAndSanitizeEffort(t *testing.T) {
	fourTier := []any{"low", "medium", "high", "xhigh"}
	threeTier := []any{"low", "medium", "high"}
	if got := ClampEffort(threeTier, "xhigh"); got != "high" {
		t.Fatalf("ClampEffort(threeTier, xhigh) = %q, want high", got)
	}
	if got := ClampEffort(threeTier, "medium"); got != "medium" {
		t.Fatalf("ClampEffort(threeTier, medium) = %q, want medium", got)
	}
	if got := ClampEffort(threeTier, "minimal"); got != "low" {
		t.Fatalf("ClampEffort(threeTier, minimal) = %q, want low", got)
	}
	if got := ClampEffort(fourTier, "max"); got != "xhigh" {
		t.Fatalf("ClampEffort(fourTier, max) = %q, want xhigh", got)
	}

	cat := O(
		"backend", "codex",
		"models", []any{
			O("id", "m4", "reasoning", true, "efforts", fourTier),
			O("id", "m3", "reasoning", true, "efforts", threeTier),
			O("id", "plain", "reasoning", false, "efforts", []any{}),
		},
	)
	m3 := "m3"
	plain := "plain"
	if got := SanitizeEffort(cat, &m3, "xhigh"); got != "high" {
		t.Fatalf("SanitizeEffort(m3, xhigh) = %q, want high", got)
	}
	if got := SanitizeEffort(cat, &m3, "medium"); got != "medium" {
		t.Fatalf("SanitizeEffort(m3, medium) = %q, want medium", got)
	}
	if got := SanitizeEffort(cat, &plain, "high"); got != "" {
		t.Fatalf("SanitizeEffort(plain, high) = %q, want empty", got)
	}
}
