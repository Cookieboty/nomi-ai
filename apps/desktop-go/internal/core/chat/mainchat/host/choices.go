package host

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/acprt"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/claudert"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/codexrt"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/dshrt"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/projects"
)

func managedChoices(s *convstore.Store, p *projects.Store, r *mainchat.Registry, id string) []mainchat.RuntimeChoice {
	return managedChoicesWith(s, p, r, id, Deps{})
}

func managedChoicesWith(s *convstore.Store, p *projects.Store, r *mainchat.Registry, id string, deps Deps) []mainchat.RuntimeChoice {
	return managedChoicesWithEnsurer(s, p, r, id, deps, nil)
}

func managedChoicesWithEnsurer(s *convstore.Store, p *projects.Store, r *mainchat.Registry, id string, deps Deps, ensureCLI func(string) bool) []mainchat.RuntimeChoice {
	out := []mainchat.RuntimeChoice{}
	if contains(r.Available(), "api") {
		apiBridges := &cr.CapabilityBridges{
			Computer:    cr.BridgeState{Status: "native", Detail: "Nomi computer-use tools run through the managed permission broker"},
			MCP:         cr.BridgeState{Status: "native", Detail: "Configured Nomi MCP servers remain attached"},
			Persona:     cr.BridgeState{Status: "native", Detail: "Full character persona and workspace system prompts apply"},
			Memory:      cr.BridgeState{Status: "native", Detail: "Nomi conversation memory remains enabled"},
			Knowledge:   cr.BridgeState{Status: "native", Detail: "Nomi knowledge base retrieval remains enabled"},
			Skills:      cr.BridgeState{Status: "native", Detail: "Configured Nomi skills remain enabled"},
			Attachments: cr.BridgeState{Status: "bridged", Detail: "Current-turn image attachments supported; historical images do not migrate across backends"},
		}
		out = append(out, mainchat.RuntimeChoice{
			ID:              "api",
			Available:       true,
			Status:          "requires-provider",
			Login:           "not-applicable",
			Detail:          "Interactive API runtime with Nomi tools, approvals and workspace prompts; needs a configured provider",
			Degraded:        []string{"stateless native turns; history stays synced via bounded delta/full handoff"},
			Accounts:        []mainchat.RuntimeAccountOption{{ID: "chat-route", Label: "Nomi Gateway Route"}},
			Models:          []mainchat.RuntimeModelOption{{ID: "chat-route", Label: "Gateway Default (chat)"}},
			PermissionModes: append([]string(nil), apiManagedPermissionModes...),
			Bridges:         apiBridges,
		})
	}
	hasProject := id == ""
	if !hasProject {
		_, err := projectCwd(s, p, id)
		hasProject = err == nil
	}
	for _, cliID := range builtin.Ordered {
		var c mainchat.RuntimeChoice
		switch builtin.Transport(cliID) {
		case "stream-json":
			c = claudeChoice(hasProject, deps)
		case "app-server":
			c = codexChoice(hasProject, deps)
		case "acp":
			c = acpChoice(cliID, hasProject, deps)
		case "exec":
			c = dshChoice(cliID, hasProject)
		default:
			continue
		}
		if ensureCLI != nil && (c.Status == "ready" || c.Status == "no-project") {
			ensureCLI(cliID)
		}
		out = append(out, c)
	}
	return out
}

// claudeChoice is metadata-only: existence on PATH is not a login, and the
// choice never claims logged-in unless the user actually sends a turn.
func claudeChoice(hasProject bool, deps Deps) mainchat.RuntimeChoice {
	bridges := applyContextBridges("claude", baseBridgesFor("claude"), deps)
	choice := mainchat.RuntimeChoice{
		ID:              "claude",
		RequiresProject: true,
		HasLocalLogin:   boolPtr(cli.DetectLocalLogin("claude", "")),
		Login:           "not-advertised",
		Degraded:        []string{"login unverified; official CLI consults its own login only when a turn is sent"},
		Models: []mainchat.RuntimeModelOption{
			{ID: "cli-default", Label: "CLI Default"},
			{ID: "claude-sonnet-4-5", Label: "Claude Sonnet 4.5"},
			{ID: "claude-opus-4-5", Label: "Claude Opus 4.5"},
		},
		PermissionModes: claudert.PermissionModes(),
		Bridges:         bridges,
	}
	if !convstore.ManagedSupported() {
		choice.Status, choice.Detail = "unsupported-platform", "Managed Claude persistence is unsupported on this platform; existing API conversations remain available"
		return choice
	}
	base, baseErr := claudert.DefaultConfig("")
	if baseErr != nil {
		choice.Status, choice.Detail = "missing-executable", "Claude Code is not on PATH. Install and log in with the official CLI; Nomi does not treat a missing or found executable as a login."
		return choice
	}
	choice.Accounts = scanAccountOptions(base.ConfigDir)
	if !hasProject {
		choice.Status, choice.Detail = "no-project", "Experimental Claude chat requires an existing selected project; home directory access is not implied"
		return choice
	}
	choice.Available = true
	choice.Status = "ready"
	choice.Login = "unverified"
	choice.Detail = "Official Claude Code executable is present. Login is not probed or advertised; the CLI uses its own local login when you send."
	return choice
}

// codexChoice mirrors the Claude rules; a found executable is not proof of a login.
func codexChoice(hasProject bool, deps Deps) mainchat.RuntimeChoice {
	bridges := applyContextBridges("codex", baseBridgesFor("codex"), deps)
	choice := mainchat.RuntimeChoice{
		ID:              "codex",
		RequiresProject: true,
		HasLocalLogin:   boolPtr(cli.DetectLocalLogin("codex", "")),
		Login:           "not-advertised",
		Degraded:        []string{"login unverified; official CLI consults its own login only when a turn is sent"},
		Models: []mainchat.RuntimeModelOption{
			{ID: "cli-default", Label: "CLI Default"},
			{ID: "gpt-5-codex", Label: "GPT-5 Codex"},
			{ID: "o4-mini", Label: "o4-mini"},
		},
		PermissionModes: codexrt.PermissionModes(),
		Bridges:         bridges,
	}
	if !convstore.ManagedSupported() {
		choice.Status, choice.Detail = "unsupported-platform", "Managed Codex persistence is unsupported on this platform; existing API conversations remain available"
		return choice
	}
	base, baseErr := codexrt.DefaultConfig("")
	if baseErr != nil {
		choice.Status, choice.Detail = "missing-executable", "Codex CLI is not on PATH. Install and log in with the official CLI; Nomi does not treat a missing or found executable as a login."
		return choice
	}
	choice.Accounts = scanAccountOptions(base.ConfigDir)
	if !hasProject {
		choice.Status, choice.Detail = "no-project", "Experimental Codex chat requires an existing selected project; home directory access is not implied"
		return choice
	}
	choice.Available = true
	choice.Status = "ready"
	choice.Login = "unverified"
	choice.Detail = "Official Codex executable is present. Login is not probed or advertised; the CLI uses its own local login when you send."
	return choice
}

func acpChoice(cliID string, hasProject bool, deps Deps) mainchat.RuntimeChoice {
	name := builtin.FullName(cliID)
	bridges := applyContextBridges(cliID, baseBridgesFor(cliID), deps)
	choice := mainchat.RuntimeChoice{
		ID:              cliID,
		RequiresProject: true,
		HasLocalLogin:   boolPtr(cli.DetectLocalLogin(cliID, "")),
		Login:           "not-advertised",
		Degraded:        []string{"login unverified; official CLI consults its own login only when a turn is sent"},
		Models:          []mainchat.RuntimeModelOption{{ID: "cli-default", Label: "CLI Default"}},
		PermissionModes: acprt.PermissionModes(cliID),
		Bridges:         bridges,
	}
	if !convstore.ManagedSupported() {
		choice.Status, choice.Detail = "unsupported-platform", "Managed "+name+" persistence is unsupported on this platform; existing API conversations remain available"
		return choice
	}
	base, baseErr := acprt.DefaultConfig(cliID, "")
	if baseErr != nil {
		choice.Status, choice.Detail = "missing-executable", name+" executable is not on PATH. Install and configure the official CLI; Nomi does not treat a missing or found executable as a login."
		return choice
	}
	if builtin.WithAccounts(cliID) {
		choice.Accounts = scanAccountOptions(base.ConfigDir)
	} else {
		choice.Accounts = []mainchat.RuntimeAccountOption{{ID: "default", Label: "default"}}
	}
	if !hasProject {
		choice.Status, choice.Detail = "no-project", "Experimental "+name+" chat requires an existing selected project; home directory access is not implied"
		return choice
	}
	choice.Available = true
	choice.Status = "ready"
	choice.Login = "unverified"
	choice.Detail = "Official " + name + " executable is present. Login is not probed or advertised; the CLI uses its own local login when you send."
	return choice
}

func dshChoice(cliID string, hasProject bool) mainchat.RuntimeChoice {
	name := builtin.FullName(cliID)
	bridges := &cr.CapabilityBridges{
		Computer:    cr.BridgeState{Status: "unsupported", Detail: name + " runs read-only headless without Nomi computer-use tools"},
		MCP:         cr.BridgeState{Status: "unsupported", Detail: "Nomi MCP servers are not mounted into headless " + name},
		Persona:     cr.BridgeState{Status: "degraded", Detail: "Headless " + name + " does not inject Nomi persona prompts"},
		Memory:      cr.BridgeState{Status: "degraded", Detail: "Conversation history is synced via bounded handoff; Nomi memory store is not shared"},
		Knowledge:   cr.BridgeState{Status: "unsupported", Detail: "Nomi knowledge base is not mounted into " + name},
		Skills:      cr.BridgeState{Status: "unsupported", Detail: "Nomi skills are not bridged into headless " + name},
		Attachments: cr.BridgeState{Status: "unsupported", Detail: "Image attachments are unsupported in " + name + " headless profile"},
	}
	choice := mainchat.RuntimeChoice{
		ID:              cliID,
		RequiresProject: true,
		HasLocalLogin:   boolPtr(cli.DetectLocalLogin(cliID, "")),
		Login:           "not-advertised",
		Degraded:        []string{"read-only headless per-turn execution; stateless handoff across turns"},
		Accounts:        []mainchat.RuntimeAccountOption{{ID: "default", Label: "default"}},
		Models:          []mainchat.RuntimeModelOption{{ID: "cli-default", Label: "CLI Default"}},
		PermissionModes: dshrt.PermissionModes(cliID),
		Bridges:         bridges,
	}
	if !convstore.ManagedSupported() {
		choice.Status, choice.Detail = "unsupported-platform", "Managed "+name+" persistence is unsupported on this platform; existing API conversations remain available"
		return choice
	}
	if _, baseErr := dshrt.DefaultConfig(cliID, ""); baseErr != nil {
		choice.Status, choice.Detail = "missing-executable", name+" executable is not on PATH. Install and configure the CLI before enabling it in main chat."
		return choice
	}
	if !hasProject {
		choice.Status, choice.Detail = "no-project", "Experimental "+name+" chat requires an existing selected project; home directory access is not implied"
		return choice
	}
	choice.Available = true
	choice.Status = "ready"
	choice.Login = "unverified"
	choice.Detail = "Official " + name + " executable is present. Headless turns run in read-only mode with local configuration."
	return choice
}

func contains(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}
