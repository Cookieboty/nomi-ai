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

func TestParseModelsFallsBackToAcpConfigOptions(t *testing.T) {
	session := util.NewObj(
		"configOptions", []any{
			util.NewObj(
				"id", "model",
				"category", "model",
				"currentValue", "grok-4.7-build-fast",
				"options", []any{
					util.NewObj("value", "grok-4.7-build-fast", "name", "Grok 4.7 Build Fast"),
					util.NewObj("value", "grok-4.6", "name", "Grok 4.6"),
				},
			),
		},
	)
	cat := ParseModels(session)
	models, _ := cat.Get("models").([]any)
	if len(models) != 2 {
		t.Fatalf("len(models) = %d, want 2 (%s)", len(models), util.Stringify(cat))
	}
	dm := sh.AsObj(cat.Get("defaultModel"))
	if dm == nil || dm.Get("id") != "grok-4.7-build-fast" {
		t.Fatalf("defaultModel = %s, want grok-4.7-build-fast", util.Stringify(dm))
	}
}

func TestParseInitModelsFromAcpInitialize(t *testing.T) {
	initResult := util.NewObj(
		"protocolVersion", 1,
		"_meta", util.NewObj(
			"defaultAuthMethodId", "cached_token",
			"modelState", util.NewObj(
				"currentModelId", "grok-4.7",
				"availableModels", []any{
					util.NewObj(
						"modelId", "grok-4.7",
						"name", "Grok 4.7",
						"description", "SpaceXAI's latest frontier model",
						"_meta", util.NewObj(
							"totalContextTokens", 500000,
							"supportsReasoningEffort", true,
							"reasoningEffort", "high",
							"reasoningEfforts", []any{
								util.NewObj("id", "xhigh", "value", "xhigh", "default", false),
								util.NewObj("id", "high", "value", "high", "default", true),
								util.NewObj("id", "medium", "value", "medium", "default", false),
								util.NewObj("id", "low", "value", "low", "default", false),
							},
						),
					),
					util.NewObj(
						"modelId", "grok-4.7-build-fast",
						"name", "Grok 4.7 Build Fast",
						"_meta", util.NewObj(
							"supportsReasoningEffort", true,
							"reasoningEfforts", []any{
								util.NewObj("id", "high", "value", "high", "default", true),
								util.NewObj("id", "medium", "value", "medium", "default", false),
							},
						),
					),
					util.NewObj("modelId", "grok-4.6", "name", "Grok 4.6"),
					util.NewObj("modelId", "grok-4.5", "name", "Grok 4.5"),
				},
			),
		),
	)
	cat := ParseInitModels(initResult)
	if cat == nil {
		t.Fatal("ParseInitModels returned nil")
	}
	models, _ := cat.Get("models").([]any)
	if len(models) != 4 {
		t.Fatalf("len(models) = %d, want 4 (%s)", len(models), util.Stringify(cat))
	}
	dm := sh.AsObj(cat.Get("defaultModel"))
	if dm == nil || dm.Get("id") != "grok-4.7" {
		t.Fatalf("defaultModel = %s, want grok-4.7", util.Stringify(dm))
	}
	if dm.Get("reasoning") != true || dm.Get("defaultEffort") != "high" {
		t.Fatalf("expected reasoning=true and defaultEffort=high on default model, got %s", util.Stringify(dm))
	}
	efforts, _ := dm.Get("efforts").([]any)
	if len(efforts) != 4 {
		t.Fatalf("len(efforts) = %d, want 4 (%v)", len(efforts), efforts)
	}
}
