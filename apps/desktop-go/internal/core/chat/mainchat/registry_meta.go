package mainchat

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
)

type sessionTitleSource interface {
	SetTitleHandler(func(string))
}

type sessionModeSource interface {
	SetModeHandler(func(string))
}

type sessionAvailModesSource interface {
	SetAvailableModesHandler(func([]string))
}

type sessionCommandsSource interface {
	SetCommandsHandler(func([]cr.SlashCommandInfo))
}

type sessionModelSource interface {
	SetModelHandler(func(string, string))
}

type sessionNativeMetaSource interface {
	NativeSessionMeta() (sessionID, configDir string)
}

var defaultNativeTitleRetryDelays = []time.Duration{
	0,
	1500 * time.Millisecond,
	3500 * time.Millisecond,
}

func (r *Registry) SetNativeTitleLookup(fn NativeTitleLookup) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nativeTitleLookup = fn
}

func (r *Registry) SetNativeTitleRetryDelays(delays []time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(delays) == 0 {
		r.nativeTitleRetryDelays = nil
		return
	}
	r.nativeTitleRetryDelays = append([]time.Duration(nil), delays...)
}

func (r *Registry) cancelTitleLookup(id string) {
	r.mu.Lock()
	if entry, ok := r.titleLookups[id]; ok {
		delete(r.titleLookups, id)
		r.mu.Unlock()
		if entry.cancel != nil {
			entry.cancel()
		}
		return
	}
	r.mu.Unlock()
}

var reAttachedFileBlock = regexp.MustCompile(`(?s)<attached-file\b[^>]*?(?:/>|>.*?</attached-file>)`)

func isDefaultManagedTitle(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "ui.chat-settings.new-chat" || trimmed == "新对话" || trimmed == "新会话" || strings.EqualFold(trimmed, "new chat") {
		return true
	}
	if def := strings.TrimSpace(i18n.T("ui.chat-settings.new-chat")); def != "" && trimmed == def {
		return true
	}
	return false
}

func cleanManagedTitle(raw string, maxRunes int) string {
	s := reAttachedFileBlock.ReplaceAllString(raw, " ")
	s = clisdk.StripCarriedContext(s)
	s = strings.Join(strings.Fields(s), " ")
	if s == "" || maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

func (r *Registry) syncTurnStartedMeta(id string, a *actor, text string) {
	if a == nil || a.lease == nil {
		return
	}
	heuristic := cleanManagedTitle(text, 30)
	var appliedAuto string
	_ = a.lease.UpdateMeta(func(meta map[string]any) bool {
		meta["updatedAt"] = time.Now().UnixMilli()
		curName, _ := meta["name"].(string)
		if heuristic != "" && isDefaultManagedTitle(curName) {
			meta["name"] = heuristic
			appliedAuto = heuristic
		}
		return true
	})
	if appliedAuto != "" {
		r.mu.Lock()
		if r.autoTitles == nil {
			r.autoTitles = map[string]managedAutoTitle{}
		}
		r.autoTitles[id] = managedAutoTitle{Name: appliedAuto, Source: "heuristic"}
		r.mu.Unlock()
	}
}

func (r *Registry) syncTurnCompletedMeta(id string, rawRuntime cr.Runtime, e cr.Event) {
	r.mu.Lock()
	a := r.actors[id]
	r.mu.Unlock()
	if a == nil || a.lease == nil {
		return
	}
	model := strings.TrimSpace(e.Model)
	if model == "" || model == "cli-default" || model == "chat-route" {
		model = ""
		msgs := a.session.Messages()
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "assistant" {
				m := strings.TrimSpace(msgs[i].Model)
				if m != "" && m != "cli-default" && m != "chat-route" {
					model = m
				}
				break
			}
		}
	}
	var curName string
	_ = a.lease.UpdateMeta(func(meta map[string]any) bool {
		meta["updatedAt"] = time.Now().UnixMilli()
		if model != "" {
			meta["modelId"] = model
		}
		curName, _ = meta["name"].(string)
		return true
	})
	r.scheduleNativeTitleLookup(id, a, rawRuntime, e, curName)
}

func (r *Registry) scheduleNativeTitleLookup(id string, a *actor, rawRuntime cr.Runtime, e cr.Event, curName string) {
	if a == nil || a.ctx == nil || a.ctx.Err() != nil {
		return
	}
	backend := strings.TrimSpace(a.session.Checkpoint().Selected.Identity.DriverID)
	if backend == "" || backend == "api" {
		return
	}

	r.mu.Lock()
	lookup := r.nativeTitleLookup
	rec := r.autoTitles[id]
	delays := r.nativeTitleRetryDelays
	closed := r.closed
	r.mu.Unlock()
	if closed || lookup == nil {
		return
	}
	initialDefault := isDefaultManagedTitle(curName)
	if !initialDefault && (rec.Name == "" || curName != rec.Name || rec.Source == "native") {
		return
	}

	nativeSID := strings.TrimSpace(e.NativeSessionID)
	configDir := ""
	type unwrapper interface {
		UnwrapRuntime() cr.Runtime
	}
	rt := rawRuntime
	for rt != nil {
		if src, ok := rt.(sessionNativeMetaSource); ok {
			sid, cfgDir := src.NativeSessionMeta()
			if s := strings.TrimSpace(sid); s != "" {
				nativeSID = s
			}
			configDir = strings.TrimSpace(cfgDir)
			break
		}
		if u, ok := rt.(unwrapper); ok {
			next := u.UnwrapRuntime()
			if next == rt {
				break
			}
			rt = next
			continue
		}
		break
	}
	if nativeSID == "" {
		return
	}
	if len(delays) == 0 {
		delays = defaultNativeTitleRetryDelays
	} else {
		delays = append([]time.Duration(nil), delays...)
	}
	hadRecordedTitle := rec.Name != ""

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	if r.titleLookups == nil {
		r.titleLookups = map[string]titleLookupEntry{}
	}
	if prev, ok := r.titleLookups[id]; ok {
		delete(r.titleLookups, id)
		if prev.cancel != nil {
			prev.cancel()
		}
	}
	r.lookupSeq++
	mySeq := r.lookupSeq
	ctx, cancel := context.WithCancel(a.ctx)
	r.titleLookups[id] = titleLookupEntry{seq: mySeq, cancel: cancel}
	r.mu.Unlock()

	go func(expectedActor *actor) {
		defer func() {
			cancel()
			r.mu.Lock()
			if cur, ok := r.titleLookups[id]; ok && cur.seq == mySeq {
				delete(r.titleLookups, id)
			}
			r.mu.Unlock()
		}()
		canAccept := func() bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.closed || r.actors[id] != expectedActor {
				return false
			}
			cur := r.autoTitles[id]
			if cur.Source == "native" {
				return false
			}
			if cur.Name != "" {
				return true
			}
			return !hadRecordedTitle && initialDefault
		}
		for _, wait := range delays {
			if wait > 0 {
				timer := time.NewTimer(wait)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			} else if ctx.Err() != nil {
				return
			}
			if !canAccept() {
				return
			}
			if title := strings.TrimSpace(lookup(ctx, backend, nativeSID, configDir)); title != "" {
				if !canAccept() {
					return
				}
				r.ApplyNativeTitle(id, title)
				return
			}
		}
	}(a)
}

// ApplyNativeTitle updates the managed conversation title when the active runtime pushes
// a session title and the conversation still has a default, heuristic, smart, or earlier native title.
func (r *Registry) ApplyNativeTitle(id, rawTitle string) {
	next := cleanManagedTitle(rawTitle, 60)
	if next == "" {
		return
	}
	r.mu.Lock()
	a := r.actors[id]
	rec := r.autoTitles[id]
	var gen uint64
	if r.titleGens != nil {
		gen = r.titleGens[id]
	}
	r.mu.Unlock()
	if a == nil || a.lease == nil {
		return
	}
	updated := false
	err := a.lease.UpdateMeta(func(meta map[string]any) bool {
		curName, _ := meta["name"].(string)
		if !isDefaultManagedTitle(curName) && (rec.Name == "" || curName != rec.Name) {
			return false
		}
		if curName == next {
			return false
		}
		meta["name"] = next
		updated = true
		return true
	})
	if err == nil {
		promoted := false
		r.mu.Lock()
		var curGen uint64
		if r.titleGens != nil {
			curGen = r.titleGens[id]
		}
		if r.actors[id] == a && curGen == gen {
			if r.autoTitles == nil {
				r.autoTitles = map[string]managedAutoTitle{}
			}
			if updated || (rec.Name != "" && rec.Name == next && rec.Source != "native") {
				r.autoTitles[id] = managedAutoTitle{Name: next, Source: "native"}
				promoted = true
			}
		}
		r.mu.Unlock()
		if updated || promoted {
			r.cancelTitleLookup(id)
		}
		if updated {
			r.changed(id)
		}
	}
}

type ManagedLongContext struct {
	Model  string   `json:"model"`
	On     bool     `json:"on"`
	Tokens *float64 `json:"tokens,omitempty"`
}

type ManagedMetaPatch struct {
	Name               *string
	AutoTitle          bool
	PinnedAtSet        bool
	PinnedAt           *int64
	ArchivedAtSet      bool
	ArchivedAt         *int64
	ReasoningEffortSet bool
	ReasoningEffort    *string
	LongContextSet     bool
	LongContext        *ManagedLongContext
}

// UpdateMeta applies controlled sidebar metadata changes (name, pinnedAt, archivedAt, reasoningEffort, longContext) on a managed conversation.
func (r *Registry) UpdateMeta(id string, patch ManagedMetaPatch) error {
	var nextName *string
	if patch.Name != nil {
		var trimmed string
		if patch.AutoTitle {
			trimmed = cleanManagedTitle(*patch.Name, 60)
		} else {
			trimmed = strings.TrimSpace(*patch.Name)
		}
		if trimmed == "" {
			return cr.ErrBadEdit
		}
		nextName = &trimmed
	}
	var nextEffort *string
	if patch.ReasoningEffortSet && patch.ReasoningEffort != nil {
		trimmed := strings.TrimSpace(*patch.ReasoningEffort)
		if trimmed == "" {
			return cr.ErrBadEdit
		}
		nextEffort = &trimmed
	}
	var nextLong *ManagedLongContext
	if patch.LongContextSet && patch.LongContext != nil {
		trimmedModel := strings.TrimSpace(patch.LongContext.Model)
		if trimmedModel == "" {
			return cr.ErrBadEdit
		}
		var tok *float64
		if patch.LongContext.Tokens != nil && *patch.LongContext.Tokens > 0 {
			v := *patch.LongContext.Tokens
			tok = &v
		}
		nextLong = &ManagedLongContext{Model: trimmedModel, On: patch.LongContext.On, Tokens: tok}
	}
	a, err := r.get(id)
	if err != nil {
		return err
	}
	r.mu.Lock()
	rec := r.autoTitles[id]
	var gen uint64
	if r.titleGens != nil {
		gen = r.titleGens[id]
	}
	if nextName != nil && !patch.AutoTitle {
		if r.titleGens == nil {
			r.titleGens = map[string]uint64{}
		}
		r.titleGens[id]++
		delete(r.autoTitles, id)
	}
	r.mu.Unlock()
	if nextName != nil && !patch.AutoTitle {
		r.cancelTitleLookup(id)
	}
	changed := false
	wroteAutoName := false
	err = a.lease.UpdateMeta(func(meta map[string]any) bool {
		dirty := false
		if nextName != nil {
			cur, _ := meta["name"].(string)
			if patch.AutoTitle {
				if cur != *nextName && (isDefaultManagedTitle(cur) || (rec.Name != "" && cur == rec.Name && rec.Source == "heuristic")) {
					meta["name"] = *nextName
					dirty = true
					wroteAutoName = true
				}
			} else if cur != *nextName {
				meta["name"] = *nextName
				dirty = true
			}
		}
		if patch.PinnedAtSet {
			if patch.PinnedAt != nil {
				cur, has := parseMetaInt64(meta["pinnedAt"])
				if !has || cur != *patch.PinnedAt {
					meta["pinnedAt"] = *patch.PinnedAt
					dirty = true
				}
			} else if _, exists := meta["pinnedAt"]; exists {
				delete(meta, "pinnedAt")
				dirty = true
			}
		}
		if patch.ArchivedAtSet {
			if patch.ArchivedAt != nil {
				cur, has := parseMetaInt64(meta["archivedAt"])
				if !has || cur != *patch.ArchivedAt {
					meta["archivedAt"] = *patch.ArchivedAt
					dirty = true
				}
			} else if _, exists := meta["archivedAt"]; exists {
				delete(meta, "archivedAt")
				dirty = true
			}
		}
		if patch.ReasoningEffortSet {
			if nextEffort != nil {
				cur, has := meta["reasoningEffort"].(string)
				if !has || cur != *nextEffort {
					meta["reasoningEffort"] = *nextEffort
					dirty = true
				}
			} else if _, exists := meta["reasoningEffort"]; exists {
				delete(meta, "reasoningEffort")
				dirty = true
			}
		}
		if patch.LongContextSet {
			if nextLong != nil {
				curMap, ok := meta["longContext"].(map[string]any)
				curModel, _ := curMap["model"].(string)
				curOn, hasOn := curMap["on"].(bool)
				curTok, hasTok := curMap["tokens"].(float64)
				var nextTok float64
				hasNextTok := nextLong.Tokens != nil && *nextLong.Tokens > 0
				if hasNextTok {
					nextTok = *nextLong.Tokens
				}
				if !ok || !hasOn || curModel != nextLong.Model || curOn != nextLong.On || hasTok != hasNextTok || (hasNextTok && curTok != nextTok) {
					nextMap := map[string]any{
						"model": nextLong.Model,
						"on":    nextLong.On,
					}
					if hasNextTok {
						nextMap["tokens"] = nextTok
					}
					meta["longContext"] = nextMap
					dirty = true
				}
			} else if _, exists := meta["longContext"]; exists {
				delete(meta, "longContext")
				dirty = true
			}
		}
		changed = dirty
		return dirty
	})
	if err != nil {
		return err
	}
	if nextName != nil && patch.AutoTitle && wroteAutoName {
		r.mu.Lock()
		var curGen uint64
		if r.titleGens != nil {
			curGen = r.titleGens[id]
		}
		if r.actors[id] == a && curGen == gen {
			if r.autoTitles == nil {
				r.autoTitles = map[string]managedAutoTitle{}
			}
			r.autoTitles[id] = managedAutoTitle{Name: *nextName, Source: "smart"}
		}
		r.mu.Unlock()
	}
	if changed {
		r.changed(id)
	}
	return nil
}

func parseMetaInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case int64:
		return x, true
	case float64:
		return int64(x), true
	default:
		return 0, false
	}
}

func (r *Registry) applyRuntimeMode(id, mode string) {
	if mode == "" {
		return
	}
	r.mu.Lock()
	a := r.actors[id]
	r.mu.Unlock()
	if a == nil {
		return
	}
	a.session.SyncPermissionMode(mode)
	r.streamChanged(id)
}

func (r *Registry) applyRuntimeAvailableModes(id string, modes []string) {
	if len(modes) == 0 {
		return
	}
	r.mu.Lock()
	if r.actors[id] == nil {
		r.mu.Unlock()
		return
	}
	if r.liveModes == nil {
		r.liveModes = map[string][]string{}
	}
	r.liveModes[id] = append([]string(nil), modes...)
	r.mu.Unlock()
	r.changed(id)
}

func (r *Registry) applyRuntimeCommands(id string, cmds []cr.SlashCommandInfo) {
	r.mu.Lock()
	a := r.actors[id]
	r.mu.Unlock()
	if a == nil {
		return
	}
	a.session.SetCommands(cmds)
	r.streamChanged(id)
}

func (r *Registry) applyRuntimeModel(id, model, effort string) {
	if model == "" && effort == "" {
		return
	}
	r.mu.Lock()
	a := r.actors[id]
	r.mu.Unlock()
	if a == nil {
		return
	}
	a.session.SyncModel(model, effort)
	r.streamChanged(id)
}
