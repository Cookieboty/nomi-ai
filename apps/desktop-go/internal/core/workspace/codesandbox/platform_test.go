package sandbox

import "testing"

func TestPythonPlatformSandboxAvailableWindowsRemainsFalse(t *testing.T) {
	av := PythonPlatformSandboxAvailable("win32")
	if av.Available {
		t.Fatalf("Windows PythonPlatformSandboxAvailable must remain false, got %+v", av)
	}
	if av.Kind != "none" || av.Reason != "windows-no-fs-jail" {
		t.Fatalf("unexpected win32 availability metadata: %+v", av)
	}
	plan := PlanPythonSandbox(PlanOpts{
		Python:     "python",
		ScriptPath: "main.py",
		TmpDir:     `C:\tmp`,
		Platform:   "win32",
	})
	if plan.Isolation != "none" {
		t.Fatalf("unexpected win32 isolation: %+v", plan)
	}
}
