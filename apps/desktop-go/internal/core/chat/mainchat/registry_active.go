package mainchat

import cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"

// ActiveWriteConversation describes an active main-chat CLI session running in a non-read-only mode.
type ActiveWriteConversation struct {
	ConversationID string
	Cwd            string
}

// ActiveWritingConversations returns active non-read-only mainchat conversations with a bound workspace directory.
func (r *Registry) ActiveWritingConversations() []ActiveWriteConversation {
	type item struct {
		id      string
		session *cr.Session
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	snap := make([]item, 0, len(r.actors))
	for id, a := range r.actors {
		if a != nil && a.session != nil {
			snap = append(snap, item{id: id, session: a.session})
		}
	}
	r.mu.Unlock()

	var out []ActiveWriteConversation
	for _, x := range snap {
		st := x.session.State()
		if st.Phase != cr.PhasePreparing && st.Phase != cr.PhaseRunning && st.Phase != cr.PhaseCanceling {
			continue
		}
		if st.PermissionMode == "deny" || st.PermissionMode == "plan" {
			continue
		}
		cwd := x.session.Checkpoint().Selected.Identity.Cwd
		if cwd == "" {
			continue
		}
		out = append(out, ActiveWriteConversation{
			ConversationID: x.id,
			Cwd:            cwd,
		})
	}
	return out
}
