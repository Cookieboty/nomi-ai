package cli

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestHistoryDeleteWaitsForRunningSession(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "exit", true: "stop-failure"}[fail], func(t *testing.T) {
			home := t.TempDir()
			file := filepath.Join(home, ".claude", "projects", "work", "running.jsonl")
			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(`{"type":"user","sessionId":"running","message":{"role":"user","content":"test session"}}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			closing := make(chan struct{})
			release := make(chan struct{})
			var open, deleted, settled atomic.Bool
			open.Store(true)

			service := NewSessionHistoryService(SessionHistoryDeps{
				Home: home, HasHome: true, Env: util.NewObj(),
				OpenKeys: func() map[string]bool { return map[string]bool{"claude:running": open.Load()} },
				CloseSession: func(backend, id string) error {
					if backend != "claude" || id != "running" {
						t.Fatalf("wrong session %s:%s", backend, id)
					}
					close(closing)
					<-release
					settled.Store(true)
					if fail {
						return errors.New("could not stop")
					}
					open.Store(false)
					return nil
				},
				RemovePath: func(path string) error {
					if open.Load() || !settled.Load() {
						t.Fatal("deleted before process exit")
					}
					deleted.Store(true)
					return os.RemoveAll(path)
				},
			})

			type resPair struct {
				res *util.Obj
				err error
			}
			doneCh := make(chan resPair, 1)
			go func() {
				r, err := service.Remove("claude", "running")
				doneCh <- resPair{r, err}
			}()

			<-closing
			select {
			case <-doneCh:
				t.Fatal("delete must await the process")
			default:
			}
			if deleted.Load() {
				t.Fatal("delete must await the process")
			}
			close(release)

			got := <-doneCh
			result, err := got.res, got.err
			if err != nil {
				t.Fatal(err)
			}
			if result.Get("ok") != !fail || deleted.Load() == fail {
				t.Fatalf("result=%s deleted=%v", util.Stringify(result), deleted.Load())
			}
			if fail {
				if _, err := os.Stat(file); err != nil {
					t.Fatal("failed stop must preserve the transcript")
				}
			} else if _, err := os.Stat(file); !os.IsNotExist(err) {
				t.Fatalf("transcript remains: %v", err)
			}
		})
	}
}

func TestHistoryDeleteTabUsesCurrentIdentity(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, ".claude", "projects", "work", "native.jsonl")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"type":"user","sessionId":"native","message":{"role":"user","content":"test session"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The UI opened its confirmation before the native identity was published.
	current := util.NewObj("backend", "claude", "sessionId", "")
	closed, deleted := false, false
	service := NewSessionHistoryService(SessionHistoryDeps{
		Home: home, HasHome: true, Env: util.NewObj(),
		TabSession: func(id string) *util.Obj {
			if id != "tab" {
				t.Fatalf("wrong tab %s", id)
			}
			return current
		},
		CloseTab: func(string) error {
			t.Error("native session must use the process exit barrier")
			return nil
		},
		CloseSession: func(backend, id string) error {
			if backend != "claude" || id != "native" {
				t.Fatalf("stale session %s:%s", backend, id)
			}
			closed = true
			return nil
		},
		RemovePath: func(path string) error {
			if !closed {
				t.Error("deleted before closing current session")
			}
			deleted = true
			return nil
		},
	})
	current.Set("sessionId", "native") // Arrives while the confirmation dialog is open.
	result, err := service.RemoveTab("tab")
	if err != nil || result.Get("ok") != true || !deleted {
		t.Fatalf("result=%v err=%v deleted=%v", result, err, deleted)
	}
}

func TestHistoryDeleteTabWithoutNativeSession(t *testing.T) {
	for _, exists := range []bool{false, true} {
		closed := false
		service := NewSessionHistoryService(SessionHistoryDeps{
			TabSession: func(id string) *util.Obj {
				if !exists {
					return nil
				}
				return util.NewObj("backend", "claude", "sessionId", "")
			},
			CloseTab: func(id string) error {
				if id != "tab" {
					t.Fatalf("wrong tab %s", id)
				}
				closed = true
				return nil
			},
			CloseSession: func(string, string) error { t.Fatal("no native session to delete"); return nil },
		})
		result, err := service.RemoveTab("tab")
		if err != nil || result.Get("ok") != exists || closed != exists {
			t.Fatalf("result=%v err=%v closed=%v", result, err, closed)
		}
	}
}

func TestHistoryPermanentDeleteRemovesRecordAndAttachments(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "projects", "work")
	file, attachments := filepath.Join(dir, "native.jsonl"), filepath.Join(dir, "native")
	if err := os.MkdirAll(attachments, 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{
		file:                                    `{"type":"user","sessionId":"native","message":{"role":"user","content":"permanent delete"}}` + "\n",
		filepath.Join(attachments, "image.png"): "attachment",
		filepath.Join(dir, "unrelated.jsonl"):   `{"type":"user","sessionId":"unrelated","message":{"role":"user","content":"keep"}}` + "\n",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	service := NewSessionHistoryService(SessionHistoryDeps{
		Home: home, HasHome: true, Env: util.NewObj(),
		RemovePath: func(path string) error {
			return os.RemoveAll(path)
		},
	})
	result, err := service.Remove("claude", "native")
	if err != nil || result.Get("ok") != true {
		t.Fatalf("result=%v err=%v", result, err)
	}
	for _, path := range []string{file, attachments} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("permanent deletion left %s: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "unrelated.jsonl")); err != nil {
		t.Fatal("unrelated history was deleted", err)
	}
	for _, f := range service.sessionFiles("claude", "claude:native") {
		t.Errorf("deleted session still listed: %s", f.Path)
	}
}

func TestHistoryDiscoversAndDeletesFromCustomLauncherClaudeDirs(t *testing.T) {
	home := t.TempDir()
	customConfig := filepath.Join(t.TempDir(), "custom-claude-config")
	customFile := filepath.Join(customConfig, "projects", "work", "custom-sess.jsonl")
	if err := os.MkdirAll(filepath.Dir(customFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(customFile, []byte(`{"type":"user","sessionId":"custom-sess","message":{"role":"user","content":"from custom launcher"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewSessionHistoryService(SessionHistoryDeps{
		Home: home, HasHome: true, Env: util.NewObj(),
		ClaudeConfigDirs: func() []string { return []string{customConfig} },
		RemovePath: func(path string) error {
			return os.RemoveAll(path)
		},
	})
	listRes, err := service.List("claude", HistoryPageOpts{})
	if err != nil {
		t.Fatal(err)
	}
	items, _ := listRes.Get("items").([]any)
	if len(items) != 1 || items[0].(*util.Obj).Get("sessionId") != "custom-sess" {
		t.Fatalf("expected custom launcher history session, got: %s", util.Stringify(listRes))
	}
	delRes, err := service.Remove("claude", "custom-sess")
	if err != nil || delRes.Get("ok") != true {
		t.Fatalf("delete custom launcher history failed: res=%v err=%v", delRes, err)
	}
	if _, err := os.Stat(customFile); !os.IsNotExist(err) {
		t.Fatalf("custom launcher session file still exists: %v", err)
	}
}
