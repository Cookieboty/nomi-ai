package secretredact

import (
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/util"
)

func TestTextMasksCommonSecretShapes(t *testing.T) {
	for _, in := range []string{
		"curl -H 'Authorization: Bearer abcdefghijkl' https://x",
		"OPENAI_API_KEY=sk-live-1234567890 node app.js",
		"gh auth login --token ghp_abcdefghijklmnop",
		"https://api.example.com/v1?api_key=topsecret&x=1",
		"export XAI=xai_ABCDEFGHIJKLMNOP",
	} {
		out := Text(in)
		for _, leak := range []string{"abcdefghijkl", "sk-live-1234567890", "ghp_abcdefghijklmnop", "topsecret", "xai_ABCDEFGHIJKLMNOP"} {
			if strings.Contains(out, leak) {
				t.Errorf("Text(%q) = %q still contains %q", in, out, leak)
			}
		}
	}
	if got := Text("echo hello world"); got != "echo hello world" {
		t.Errorf("plain text changed: %q", got)
	}
}

func TestValueMasksSecretKeysAndNestedStrings(t *testing.T) {
	in := util.NewObj(
		"command", "deploy --api-key sk-abcdefghijkl",
		"env", util.NewObj("GITHUB_TOKEN", "ghp_xxxxxxxxxxxxxxxx", "PATH", "/usr/bin"),
		"password", "hunter2hunter2",
		"max_tokens", float64(100),
		"files", []any{"a.txt", map[string]any{"client_secret": "zzz", "name": "b"}},
	)
	out := util.Stringify(Value(in))
	for _, leak := range []string{"sk-abcdefghijkl", "ghp_xxxxxxxxxxxxxxxx", "hunter2hunter2", "zzz"} {
		if strings.Contains(out, leak) {
			t.Fatalf("Value leaked %q: %s", leak, out)
		}
	}
	for _, keep := range []string{"/usr/bin", "a.txt", `"max_tokens":100`, `"name":"b"`} {
		if !strings.Contains(out, keep) {
			t.Fatalf("Value dropped %q: %s", keep, out)
		}
	}
	if util.Stringify(in) == out {
		t.Fatal("input must not be mutated / output must differ")
	}
	if !strings.Contains(util.Stringify(in), "hunter2hunter2") {
		t.Fatal("Value must not mutate its input")
	}
}
