package conversationruntime

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ExternalAppend is a process-local, idle-only lease for appending product
// entries that were NOT produced by a runtime turn (e.g. the "sent as a
// background task" record: the user's goal plus the reply that carries the task
// id). While held the session is not idle, so no turn, switch, edit or rewind
// can start; the holder may do slow work outside the session lock (create the
// background task) and then Commit the entries in ONE durable checkpoint.
//
// The appended entries are plain ledger history: a later runtime turn hands
// them off by the normal delta / full rules (they are never claimed as
// delivered to any native session and never become native tool history).
// Like the switch lease it is not restored from checkpoints.
type ExternalAppend struct {
	c    *Session
	done bool
}

// ReserveExternalAppend takes the lease when the session is fully idle (no
// active / uncertain turn, no queue, no approval, no background work, no
// pending or in-flight switch, no storage halt); otherwise ErrBusy (or the
// halting storage error).
func (c *Session) ReserveExternalAppend() (*ExternalAppend, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.storageErr != nil {
		return nil, c.storageErr
	}
	if !c.idleLocked(false) {
		return nil, ErrBusy
	}
	c.appending = true
	return &ExternalAppend{c: c}, nil
}

// Release gives the lease back without writing. Safe to call after Commit.
func (x *ExternalAppend) Release() {
	if x == nil || x.c == nil {
		return
	}
	x.c.mu.Lock()
	defer x.c.mu.Unlock()
	if !x.done {
		x.done = true
		x.c.appending = false
	}
}

// Commit validates every entry first, then appends all of them (revision 1,
// new orders) and persists one checkpoint. Nothing is appended when any entry
// is invalid or any ID already exists. A persistence failure rolls the ledger
// back and halts the session (see persistLocked). The lease is released either
// way; a Commit after Release fails with ErrBusy.
func (x *ExternalAppend) Commit(entries []Entry) ([]Entry, error) {
	if x == nil || x.c == nil {
		return nil, ErrBadEdit
	}
	c := x.c
	c.mu.Lock()
	defer c.mu.Unlock()
	if x.done {
		return nil, ErrBusy
	}
	x.done = true
	c.appending = false
	if c.storageErr != nil {
		return nil, c.storageErr
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: no entries", ErrBadEdit)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if err := validateExternalEntry(e); err != nil {
			return nil, err
		}
		if seen[e.ID] {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateID, e.ID)
		}
		seen[e.ID] = true
		if _, ok := c.ledger.Latest(e.ID); ok {
			return nil, fmt.Errorf("%w: %q", ErrDuplicateID, e.ID)
		}
		for _, q := range c.queue {
			if q.MessageID == e.ID {
				return nil, fmt.Errorf("%w: %q", ErrDuplicateID, e.ID)
			}
		}
	}
	out := make([]Entry, 0, len(entries))
	for _, e := range entries {
		e.Revision, e.Order, e.Tombstone = 0, 0, false
		stored, err := c.ledger.Append(e)
		if err != nil {
			// Validated above; only reachable on an internal inconsistency.
			// Restore the last durable unit so no partial batch stays visible.
			if restored, rerr := restoreCheckpoint(c.lastCheckpoint, false); rerr == nil {
				c.ledger = restored.ledger
			}
			return nil, err
		}
		out = append(out, stored)
	}
	if err := c.persistLocked(); err != nil {
		return nil, err
	}
	return out, nil
}

func validateExternalEntry(e Entry) error {
	if strings.TrimSpace(e.ID) == "" || strings.TrimSpace(e.TurnID) == "" {
		return fmt.Errorf("%w: empty id/turn", ErrBadEdit)
	}
	switch e.Role {
	case "user", "assistant":
	default:
		return fmt.Errorf("%w: role %q", ErrBadEdit, e.Role)
	}
	if !utf8OK(e.ID) || !utf8OK(e.TurnID) || !utf8OK(e.Text) || !utf8OK(e.Origin) || !utf8OK(e.Model) {
		return ErrInvalidUTF8
	}
	if len(e.Attachments) > 0 {
		return fmt.Errorf("%w: external entries carry no attachments", ErrBadEdit)
	}
	if len(e.Raw) > 0 {
		trimmed := bytes.TrimSpace(e.Raw)
		if !json.Valid(e.Raw) || !utf8.Valid(e.Raw) || len(trimmed) == 0 || trimmed[0] != '{' {
			return fmt.Errorf("%w: raw payload must be a JSON object", ErrBadEdit)
		}
	}
	return nil
}
