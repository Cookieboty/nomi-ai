package hostports

import "testing"

func TestNomiUserAgent(t *testing.T) {
	orig := AppVersion
	t.Cleanup(func() { AppVersion = orig })

	AppVersion = "2.5.12"
	if got := NomiUserAgent(); got != "nomi/2.5.12" {
		t.Fatalf("NomiUserAgent() = %q, want %q", got, "nomi/2.5.12")
	}

	AppVersion = "0.0.0-dev"
	if got := NomiUserAgent(); got != "nomi/0.0.0-dev" {
		t.Fatalf("NomiUserAgent() = %q, want %q", got, "nomi/0.0.0-dev")
	}

	AppVersion = "   "
	if got := NomiUserAgent(); got != "nomi" {
		t.Fatalf("NomiUserAgent() = %q, want %q", got, "nomi")
	}
}
