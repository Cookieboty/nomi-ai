package grok

import (
	"testing"

	sh "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/shared"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestParseModelsCLIStandardCRLFAndDedup(t *testing.T) {
	raw := "Fetching...\rDefault model: grok-4.6 (not in the list below)\r\n\r\nAvailable models:\r\n  * grok-4.6 (default)\r\n  - grok-4.5\r\n  - grok-4.5\r\n"
	cat := ParseModelsCLI(raw)
	models, _ := cat.Get("models").([]any)
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2 (%s)", len(models), util.Stringify(cat))
	}
	m0 := sh.AsObj(models[0])
	m1 := sh.AsObj(models[1])
	if m0.Get("id") != "grok-4.6" || m0.Get("label") != "grok-4.6" || m0.Get("reasoning") != false {
		t.Fatalf("unexpected first model: %s", util.Stringify(m0))
	}
	if m1.Get("id") != "grok-4.5" {
		t.Fatalf("unexpected second model: %s", util.Stringify(m1))
	}
	dm := sh.AsObj(cat.Get("defaultModel"))
	if dm == nil || dm.Get("id") != "grok-4.6" {
		t.Fatalf("defaultModel = %s, want grok-4.6", util.Stringify(dm))
	}
}

func TestParseModelsCLIUnauthenticatedReturnsEmpty(t *testing.T) {
	raw := "\x1b[33mYou are not authenticated.\x1b[0m\n\nDefault model: grok-4.6\n\nAvailable models:\n  * grok-4.6 (default)\n  - grok-4.5\n"
	if !IsUnauthenticatedCLIOutput(raw) {
		t.Fatalf("expected IsUnauthenticatedCLIOutput to be true")
	}
	cat := ParseModelsCLI(raw)
	models, _ := cat.Get("models").([]any)
	if len(models) != 0 {
		t.Fatalf("expected empty models when unauthenticated, got %s", util.Stringify(cat))
	}
	if cat.Get("defaultModel") != nil {
		t.Fatalf("expected nil defaultModel, got %s", util.Stringify(cat.Get("defaultModel")))
	}
}

func TestParseModelsCLIDefaultMissingOrFromStarredLine(t *testing.T) {
	// 1. Default model not in available list -> defaultModel nil
	cat1 := ParseModelsCLI("Default model: grok-9.9\n\nAvailable models:\n  - grok-4.5\n")
	if models, _ := cat1.Get("models").([]any); len(models) != 1 {
		t.Fatalf("len(models) = %d, want 1", len(models))
	}
	if cat1.Get("defaultModel") != nil {
		t.Fatalf("expected nil defaultModel when default not in list, got %v", cat1.Get("defaultModel"))
	}

	// 2. No Default model header, infer from `* id (default)`
	cat2 := ParseModelsCLI("Available models:\n  - grok-4.5\n  * grok-4.7 (default)\n")
	dm := sh.AsObj(cat2.Get("defaultModel"))
	if dm == nil || dm.Get("id") != "grok-4.7" {
		t.Fatalf("defaultModel = %s, want grok-4.7", util.Stringify(dm))
	}
}
