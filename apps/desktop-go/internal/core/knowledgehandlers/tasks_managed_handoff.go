package knowledgehandlers

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
)

// managedHandoff：来源会话由内核托管（单写者）时直接发后台任务。内核先预留空闲会话（忙则拒绝、不建任务），
// 再建后台任务（执行者 kind=nomi，与会话底座无关），最后把「用户目标 + 带 handoffTaskId 的回复」
// 两条记录一次落盘写进会话。同一 messageId 重试返回已记录的任务，不再新建。
// handled=false：不是托管会话，调用方照旧建任务、由视图写记录。
func managedHandoff(s *tasks.Service, record ManagedHandoffFunc, messageID string, hin tasks.HandoffInput) (tasks.Task, bool, error) {
	if messageID == "" {
		messageID = newHandoffMessageID()
	}
	var task tasks.Task
	taskID, created, handled, err := record(hin.ConversationID, messageID, hin.UserGoal,
		i18n.T("ui.providers-schedule.task-handoff-initial-reply"),
		func() (string, error) {
			t, err := s.CreateHandoff(hin)
			if err != nil {
				return "", err
			}
			task = t
			return t.ID, nil
		})
	if !handled {
		return tasks.Task{}, false, nil
	}
	if err != nil {
		if created && taskID != "" {
			// 任务建好了但记录没写进会话：撤回这个任务，不留一个会话里看不到入口的后台任务
			if res, cerr := s.Command(taskID, tasks.Command{Type: "cancel"}); cerr != nil || !res.OK {
				log.Printf("[tasks] WARN managed handoff withdraw %s: %v %+v", taskID, cerr, res)
			}
		}
		var he *tasks.HandoffError
		if errors.As(err, &he) {
			return tasks.Task{}, true, handoffErr(err)
		}
		var ce *contract.Error
		if errors.As(err, &ce) {
			return tasks.Task{}, true, err
		}
		return tasks.Task{}, true, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
	}
	if task.ID == "" {
		// 幂等命中：这一条已经记录过，返回当时建的任务
		rec := s.Runtime.Get(taskID)
		if rec == nil {
			return tasks.Task{}, true, &contract.Error{Code: "TASKS_NOT_FOUND", Message: "recorded handoff task no longer exists"}
		}
		task = rec.Task
	}
	return task, true, nil
}

func newHandoffMessageID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "bg_" + hex.EncodeToString(b[:])
}
