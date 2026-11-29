package procbox

import "testing"

func TestBuildWindowsPolicyStrict(t *testing.T) {
	p := BuildWindowsPolicy(Config{Profile: ProfileStrict})

	if p.Profile != ProfileStrict {
		t.Fatalf("profile = %q, want %q", p.Profile, ProfileStrict)
	}
	wantJob := JobLimitKillOnJobClose |
		JobLimitDieOnUnhandledException |
		JobLimitActiveProcess |
		JobLimitJobMemory
	if p.JobLimitFlags != wantJob {
		t.Fatalf("JobLimitFlags = %#x, want %#x", p.JobLimitFlags, wantJob)
	}
	if p.JobLimitFlags&(JobLimitBreakawayOK|JobLimitSilentBreakawayOK) != 0 {
		t.Fatalf("strict policy must never allow breakaway: %#x", p.JobLimitFlags)
	}
	if p.ActiveProcessLimit != defaultStrictMaxProcesses {
		t.Fatalf("ActiveProcessLimit = %d, want %d", p.ActiveProcessLimit, defaultStrictMaxProcesses)
	}
	if p.JobMemoryBytes != defaultStrictMemoryBytes {
		t.Fatalf("JobMemoryBytes = %d, want %d", p.JobMemoryBytes, defaultStrictMemoryBytes)
	}

	wantUI := UILimitHandles |
		UILimitReadClipboard |
		UILimitWriteClipboard |
		UILimitSystemParameters |
		UILimitDisplaySettings |
		UILimitGlobalAtoms |
		UILimitDesktop |
		UILimitExitWindows
	if p.UIRestrictionFlags != wantUI {
		t.Fatalf("UIRestrictionFlags = %#x, want %#x", p.UIRestrictionFlags, wantUI)
	}

	wantToken := TokenDisableMaxPrivilege | TokenLuaToken
	if p.RestrictedTokenFlags != wantToken {
		t.Fatalf("RestrictedTokenFlags = %#x, want %#x", p.RestrictedTokenFlags, wantToken)
	}
	if p.RestrictedTokenFlags&TokenSandboxInert != 0 {
		t.Fatalf("RestrictedTokenFlags must never set SANDBOX_INERT: %#x", p.RestrictedTokenFlags)
	}
}

func TestBuildWindowsPolicyCLI(t *testing.T) {
	p := BuildWindowsPolicy(Config{Profile: ProfileCLI})

	if p.Profile != ProfileCLI {
		t.Fatalf("profile = %q, want %q", p.Profile, ProfileCLI)
	}
	wantJob := JobLimitKillOnJobClose |
		JobLimitDieOnUnhandledException |
		JobLimitActiveProcess
	if p.JobLimitFlags != wantJob {
		t.Fatalf("JobLimitFlags = %#x, want %#x", p.JobLimitFlags, wantJob)
	}
	if p.JobLimitFlags&(JobLimitBreakawayOK|JobLimitSilentBreakawayOK) != 0 {
		t.Fatalf("cli policy must never allow breakaway: %#x", p.JobLimitFlags)
	}
	if p.ActiveProcessLimit != defaultCLIMaxProcesses {
		t.Fatalf("ActiveProcessLimit = %d, want %d", p.ActiveProcessLimit, defaultCLIMaxProcesses)
	}
	if p.JobMemoryBytes != 0 {
		t.Fatalf("JobMemoryBytes = %d, want 0", p.JobMemoryBytes)
	}

	wantUI := UILimitSystemParameters |
		UILimitDisplaySettings |
		UILimitGlobalAtoms |
		UILimitDesktop |
		UILimitExitWindows
	if p.UIRestrictionFlags != wantUI {
		t.Fatalf("UIRestrictionFlags = %#x, want %#x", p.UIRestrictionFlags, wantUI)
	}
	if p.UIRestrictionFlags&(UILimitHandles|UILimitReadClipboard|UILimitWriteClipboard) != 0 {
		t.Fatalf("cli policy must keep handles/clipboard unrestricted: %#x", p.UIRestrictionFlags)
	}

	wantToken := TokenDisableMaxPrivilege | TokenLuaToken
	if p.RestrictedTokenFlags != wantToken {
		t.Fatalf("RestrictedTokenFlags = %#x, want %#x", p.RestrictedTokenFlags, wantToken)
	}
	if p.RestrictedTokenFlags&TokenSandboxInert != 0 {
		t.Fatalf("RestrictedTokenFlags must never set SANDBOX_INERT: %#x", p.RestrictedTokenFlags)
	}
}

func TestBuildWindowsPolicyOverridesAndDefault(t *testing.T) {
	p := BuildWindowsPolicy(Config{
		Profile:        ProfileStrict,
		MaxProcesses:   4,
		JobMemoryBytes: 256 << 20,
	})
	if p.ActiveProcessLimit != 4 || p.JobMemoryBytes != 256<<20 {
		t.Fatalf("custom strict overrides ignored: %+v", p)
	}

	cliWithMem := BuildWindowsPolicy(Config{
		Profile:        ProfileCLI,
		MaxProcesses:   64,
		JobMemoryBytes: 1024 << 20,
	})
	if cliWithMem.ActiveProcessLimit != 64 || cliWithMem.JobMemoryBytes != 1024<<20 || cliWithMem.JobLimitFlags&JobLimitJobMemory == 0 {
		t.Fatalf("cli overrides ignored: %+v", cliWithMem)
	}

	// 空 Profile 应回退到 ProfileStrict（fail-closed）
	def := BuildWindowsPolicy(Config{})
	if def.Profile != ProfileStrict || def.UIRestrictionFlags&UILimitWriteClipboard == 0 {
		t.Fatalf("empty profile should default to strict: %+v", def)
	}
}
