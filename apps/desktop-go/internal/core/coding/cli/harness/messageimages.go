package harness

import (
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/shared"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"strings"
)

// normalizeImageEvent runs before folding so live text and final persisted text use
// the same stable asset URL rather than a temporary path or a megabyte data URL.
func (o *Orchestrator) normalizeImageEvent(tabID string, event *util.Obj) *util.Obj {
	if o.d.ImageStore == nil {
		return event
	}
	switch event.Get("type") {
	case "text", "text-delta", "done":
		o.mu.Lock()
		tab := o.tabLocked(tabID)
		var backend string
		var store *cli.MessageImageStore
		if tab != nil {
			backend = str(tab, "backend")
			store = o.imageStoreForLocked(tabID)
		}
		o.mu.Unlock()
		if store == nil {
			return event
		}
		old := util.Str(event.Get("text"))
		text := store.Markdown(old, backend)
		if text != old {
			event = event.Clone()
			event.Set("text", text)
		}
	}
	return event
}

// Restore a CLI's user-image event without duplicating the user message already
// created when the same prompt was sent by this application.
func (o *Orchestrator) receiveUserImages(tabID string, event *util.Obj) {
	if tabID == MainTabID || o.d.ImageStore == nil {
		return
	}
	text := strings.TrimSpace(util.Str(event.Get("text")))
	if text != "" && shared.Injected(text) {
		return
	}
	o.mu.Lock()
	store := o.imageStoreForLocked(tabID)
	o.mu.Unlock()
	if store == nil {
		return
	}
	refs, _ := event.Get("images").([]any)
	images := store.Images(refs, "user")
	if len(images) == 0 {
		return
	}
	source := util.Str(event.Get("sourceId"))
	var postPayload *util.Obj
	o.mu.Lock()
	if o.tabLocked(tabID) == nil {
		o.mu.Unlock()
		return
	}
	list := o.tabMessagesLocked(tabID)
	var existing *util.Obj
	if source != "" {
		for i := len(list) - 1; i >= 0; i-- {
			msg := list[i]
			if msg != nil && msg.Get("role") == "user" && (msg.Get("cliSourceId") == source || msg.Get("id") == source) {
				existing = msg
				break
			}
		}
	}
	if existing == nil {
		for i := len(list) - 1; i >= 0; i-- {
			msg := list[i]
			if msg == nil || msg.Get("role") != "user" {
				continue
			}
			// Only an unbound local prompt can absorb its CLI echo. A different known
			// source ID with identical text still represents a distinct turn.
			if i == len(list)-1 && !strings.HasPrefix(util.Str(msg.Get("id")), "hist-") && msg.Get("cliSourceId") == nil && (text == "" || strings.TrimSpace(util.Str(msg.Get("content"))) == text) {
				existing = msg
			}
			break
		}
	}
	if existing != nil {
		if previous, ok := existing.Get("images").([]any); ok && len(previous) > 0 && existing.Get("cliSourceId") == nil {
			if source != "" {
				existing.Set("cliSourceId", source)
				o.persistMessagesLocked(tabID)
			}
			o.mu.Unlock()
			return
		}
		existing.Set("images", images)
		if text != "" {
			existing.Set("content", text)
		}
		if source != "" {
			existing.Set("cliSourceId", source)
		}
		o.persistMessagesLocked(tabID)
		postPayload = util.NewObj("tabId", tabID, "message", existing.Clone())
		o.mu.Unlock()
		o.post("harness.tabMessage", postPayload)
		return
	}
	message := util.NewObj("id", newMsgID(), "role", "user", "content", text, "images", images, "timestamp", nowMs())
	if source != "" {
		message.Set("cliSourceId", source)
	}
	postPayload = o.appendMessageLocked(tabID, message)
	o.mu.Unlock()
	if postPayload != nil {
		o.post("harness.tabMessage", postPayload)
	}
}

func (o *Orchestrator) imageStoreForLocked(tabID string) *cli.MessageImageStore {
	if o.d.ImageStore == nil {
		return nil
	}
	store := *o.d.ImageStore
	if tab := o.tabLocked(tabID); tab != nil {
		store.Cwd = str(tab, "cwd")
	}
	return &store
}

// Reopening a running tab may recover bytes from the original transcript even
// after a legacy temporary path has expired. Enrich matched turns in place;
// preserve local IDs, message order, live output and newer turns.
func (o *Orchestrator) restoreHistoryImages(tabID string, raw any) {
	if o.d.ImageStore == nil {
		return
	}
	incoming, ok := raw.([]any)
	if !ok {
		return
	}
	o.mu.Lock()
	tab := o.tabLocked(tabID)
	if tab == nil {
		o.mu.Unlock()
		return
	}
	backend := str(tab, "backend")
	store := o.imageStoreForLocked(tabID)
	o.mu.Unlock()

	history := seedMessages(incoming, nowMs)
	store.Messages(history, backend)

	var posts []*util.Obj
	o.mu.Lock()
	if o.tabLocked(tabID) == nil {
		o.mu.Unlock()
		return
	}
	changed := false
	for _, current := range o.tabMessagesLocked(tabID) {
		if current == nil || current.Get("role") != "user" {
			continue
		}
		previous, _ := current.Get("images").([]any)
		complete := len(previous) > 0
		for _, image := range previous {
			if util.AsObj(image).Get("unavailable") == true {
				complete = false
			}
		}
		if complete {
			continue
		}
		for _, candidate := range history {
			if candidate.Get("role") != "user" || candidate.Get("timestamp") != current.Get("timestamp") || candidate.Get("content") != current.Get("content") {
				continue
			}
			images, _ := candidate.Get("images").([]any)
			usable := false
			for _, image := range images {
				if util.AsObj(image).Get("unavailable") != true {
					usable = true
				}
			}
			if !usable {
				continue
			}
			// Keep valid existing attachments if only part of the history was recovered.
			merged := append([]any{}, images...)
			for i, image := range previous {
				if util.AsObj(image).Get("unavailable") == true {
					continue
				}
				if i >= len(merged) {
					merged = append(merged, image)
				} else {
					merged[i] = image
				}
			}
			current.Set("images", merged)
			posts = append(posts, util.NewObj("tabId", tabID, "message", current.Clone()))
			changed = true
			break
		}
	}
	if changed {
		o.persistMessagesLocked(tabID)
	}
	o.mu.Unlock()
	for _, p := range posts {
		o.post("harness.tabMessage", p)
	}
}
