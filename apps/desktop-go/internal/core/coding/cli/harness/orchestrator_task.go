package harness

import (
	"fmt"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// taskSend keeps plan approval and its follow-up inside the task executor's lifetime.
// All fields are accessed under Orchestrator.mu.
type taskSend struct {
	stopped bool
	planID  string
	plan    *util.Future[bool]
}

// SendTaskTab waits through execution-plan approvals, so the caller retains its
// event subscription, cancellation handle, file claims and completion reporter.
func (o *Orchestrator) SendTaskTab(id, prompt string) *util.Future[*util.Obj] {
	return o.sendTaskTab(id, prompt, func(prompt string) *util.Future[*util.Obj] {
		return o.SendTab(id, prompt, nil, false)
	})
}

func (o *Orchestrator) sendTaskTab(id, prompt string, send func(string) *util.Future[*util.Obj]) *util.Future[*util.Obj] {
	return util.AsyncFuture(func() (*util.Obj, error) {
		o.mu.Lock()
		if o.taskSends == nil {
			o.taskSends = map[string]*taskSend{}
		}
		if o.taskSends[id] != nil {
			o.mu.Unlock()
			return nil, fmt.Errorf("task turn already active: %s", id)
		}
		run := &taskSend{}
		o.taskSends[id] = run
		o.mu.Unlock()

		defer func() {
			o.mu.Lock()
			if o.taskSends[id] == run {
				delete(o.taskSends, id)
			}
			o.mu.Unlock()
		}()

		usage := util.NewObj()
		costKnown := true
		for {
			o.mu.Lock()
			stopped := run.stopped
			run.plan, run.planID = nil, ""
			o.mu.Unlock()
			if stopped {
				return nil, &StoppedError{Msg: "task stopped"}
			}
			result, err := send(prompt).Wait()
			if err != nil {
				return nil, err
			}
			o.mu.Lock()
			stopped = run.stopped
			plan := run.plan
			o.mu.Unlock()
			if stopped {
				return nil, &StoppedError{Msg: "task stopped"}
			}
			u, _ := result.Get("usage").(*util.Obj)
			for _, key := range []string{"inputTokens", "outputTokens"} {
				var n float64
				if u != nil {
					n, _ = u.Get(key).(float64)
				}
				prev, _ := usage.Get(key).(float64)
				usage.Set(key, prev+n)
			}
			cost, hasCost := float64(0), false
			if u != nil {
				cost, hasCost = u.Get("costUsd").(float64)
			}
			costKnown = costKnown && hasCost
			if costKnown {
				prev, _ := usage.Get("costUsd").(float64)
				usage.Set("costUsd", prev+cost)
			} else {
				usage.Delete("costUsd")
			}
			result = result.Clone()
			result.Set("usage", usage)
			if plan == nil {
				return result, nil
			}
			allowed, err := plan.Wait()
			if err != nil {
				return nil, err
			}
			o.mu.Lock()
			stopped = run.stopped
			o.mu.Unlock()
			if stopped {
				return nil, &StoppedError{Msg: "task stopped"}
			}
			if !allowed {
				return result, nil
			}
			prompt = i18n.T(ExecutePlanFollowUp)
		}
	})
}

type taskStopEffect struct {
	tabID  string
	planID string
	plan   *util.Future[bool]
	act    teardownActions
}

func (e *taskStopEffect) run(o *Orchestrator) {
	e.act.run(o)
	if e.plan != nil {
		o.emitEvent(e.tabID, util.NewObj("type", "permission-resolved", "id", e.planID, "reason", "cancelled"))
		e.plan.Reject(&StoppedError{Msg: "task stopped"})
	}
}

func (o *Orchestrator) stopTaskSendLocked(id string) (bool, *taskStopEffect) {
	run := o.taskSends[id]
	if run == nil {
		return false, nil
	}
	run.stopped = true
	if run.plan != nil && !isSettled(run.plan) {
		eff := &taskStopEffect{tabID: id, planID: run.planID, plan: run.plan}
		o.clearOnePermissionTimeoutLocked(id, run.planID)
		return true, eff
	}
	return true, nil
}

// ReplyTaskPermission acknowledges an approval already consumed by another UI
// or its timeout. The original SendTaskTab still owns the final outcome; a late
// inbox reply must neither start another turn nor mark that live run crashed.
func (o *Orchestrator) ReplyTaskPermission(id, requestID string, allow bool) bool {
	o.mu.Lock()
	missing := o.pendingPerms.Get(id)[requestID] == nil
	o.mu.Unlock()
	if missing {
		return true
	}
	return o.ReplyPermission(id, requestID, allow, "", "")
}
