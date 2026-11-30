package mainchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
)

// HandoffRecord is the product record of "send this as a Nomi background task"
// in a managed conversation: the user's goal and the reply that carries the
// task id (rendered as the task card). The background task itself is created
// by the caller (tasks service) and is unrelated to the conversation backend.
type HandoffRecord struct {
	// MessageID is the caller's idempotency key and the user entry ID. A retry
	// with the same ID returns the already recorded task without creating one.
	MessageID string
	UserGoal  string
	// ReplyText is the visible text of the reply entry.
	ReplyText string
}

// ErrHandoffConflict: MessageID is already used by a different ledger entry.
var ErrHandoffConflict = errors.New("message id already used by another conversation entry")

const (
	handoffOrigin   = "background-task"
	maxHandoffIDLen = 256
)

// HandoffReplyID is the stable reply entry ID for a handoff user entry.
func HandoffReplyID(messageID string) string { return messageID + "__bg_task" }

func handoffTurnID(messageID string) string { return "bg_turn_" + messageID }

// IsManaged reports whether the conversation is owned by the kernel (single
// writer). View writes to it are refused; kernel paths must write instead.
func (r *Registry) IsManaged(id string) bool {
	return r != nil && r.store != nil && r.store.IsManaged(id)
}

// RecordHandoff writes the two handoff entries into a managed conversation.
//
// It reserves the idle session first (ExternalAppend: no turn, switch, edit,
// rewind or resolve can start meanwhile), then calls create to make the
// background task, then appends both entries in ONE durable checkpoint. A busy
// conversation (streaming / switching / pending switch / approvals / unknown
// state) is refused with cr.ErrBusy BEFORE create runs, so no orphan task is
// created. When the user entry already exists with the same goal and a reply
// recording a task id, that task id is returned and create is not called.
//
// The returned created flag tells whether create ran and succeeded. When the
// final append fails after the task was created, the task id is returned along
// with the error so the caller can withdraw the task.
func (r *Registry) RecordHandoff(id string, rec HandoffRecord, create func() (string, error)) (taskID string, created bool, err error) {
	if create == nil {
		return "", false, cr.ErrBadEdit
	}
	rec.MessageID = strings.TrimSpace(rec.MessageID)
	if rec.MessageID == "" || len(rec.MessageID) > maxHandoffIDLen || !utf8.ValidString(rec.MessageID) {
		return "", false, fmt.Errorf("%w: invalid handoff message id", cr.ErrBadEdit)
	}
	goal := strings.TrimSpace(rec.UserGoal)
	if goal == "" || !utf8.ValidString(rec.UserGoal) || !utf8.ValidString(rec.ReplyText) {
		return "", false, fmt.Errorf("%w: invalid handoff goal", cr.ErrBadEdit)
	}
	a, err := r.get(id)
	if err != nil {
		return "", false, err
	}
	if prior, ok, err := recordedHandoff(a.session.Messages(), rec); ok || err != nil {
		return prior, false, err
	}
	res, err := a.session.ReserveExternalAppend()
	if err != nil {
		return "", false, err
	}
	defer res.Release()
	// A concurrent duplicate may have committed before this reservation.
	if prior, ok, err := recordedHandoff(a.session.Messages(), rec); ok || err != nil {
		return prior, false, err
	}
	taskID, err = create()
	if err != nil {
		return "", false, err
	}
	if strings.TrimSpace(taskID) == "" {
		return "", false, fmt.Errorf("%w: empty task id", cr.ErrBadEdit)
	}
	raw, err := json.Marshal(map[string]string{"handoffTaskId": taskID})
	if err != nil {
		return taskID, true, err
	}
	now := time.Now().UnixMilli()
	turn := handoffTurnID(rec.MessageID)
	_, err = res.Commit([]cr.Entry{
		{ID: rec.MessageID, TurnID: turn, Role: "user", Origin: "user", Timestamp: now, Text: rec.UserGoal},
		{ID: HandoffReplyID(rec.MessageID), TurnID: turn, Role: "assistant", Origin: handoffOrigin, Timestamp: now, Text: rec.ReplyText, Raw: raw},
	})
	if err != nil {
		r.changed(id)
		return taskID, true, err
	}
	r.syncTurnStartedMeta(id, a, rec.UserGoal)
	r.changed(id)
	return taskID, true, nil
}

// recordedHandoff finds an already recorded handoff for rec.MessageID.
func recordedHandoff(entries []cr.Entry, rec HandoffRecord) (string, bool, error) {
	var user, reply *cr.Entry
	replyID := HandoffReplyID(rec.MessageID)
	for i := range entries {
		switch entries[i].ID {
		case rec.MessageID:
			user = &entries[i]
		case replyID:
			reply = &entries[i]
		}
	}
	if user == nil && reply == nil {
		return "", false, nil
	}
	if user == nil || reply == nil || user.Tombstone || reply.Tombstone || user.Role != "user" || reply.Role != "assistant" ||
		user.Text != rec.UserGoal || len(reply.Raw) == 0 {
		return "", false, ErrHandoffConflict
	}
	var payload struct {
		HandoffTaskID string `json:"handoffTaskId"`
	}
	if json.Unmarshal(reply.Raw, &payload) != nil || strings.TrimSpace(payload.HandoffTaskID) == "" {
		return "", false, ErrHandoffConflict
	}
	return payload.HandoffTaskID, true, nil
}
