package harness

import (
	"math"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// jsToNumber = Number(v)。
func jsToNumber(v any) float64 {
	switch x := v.(type) {
	case nil:
		return 0
	case util.JSUndefined:
		return math.NaN()
	case bool:
		if x {
			return 1
		}
		return 0
	case float64:
		return x
	case string:
		return util.ToNumber(x)
	case []any:
		if len(x) == 0 {
			return 0
		}
		if len(x) == 1 {
			return jsToNumber(util.JSString(x[0]))
		}
	}
	return math.NaN()
}

func (o *Orchestrator) listTabsLocked(sbxStatus string) *util.Obj {
	tabs := []any{}
	running, queued := 0.0, 0.0
	for _, id := range o.tabs.Keys() {
		x := o.tabLocked(id)
		switch x.Get("status") {
		case "running":
			running++
		case "queued":
			queued++
		}
		agents := o.bgAgents[id]
		bg := agents.size()
		if l := o.live.claude[id]; l != nil {
			bg = len(l.bgTasks)
		}
		e := x.Clone()
		if o.dormant[id] {
			e.Set("dormant", true)
		}
		if bg != 0 {
			e.Set("background", float64(bg))
		}
		if agents.size() > 0 {
			list := []any{}
			_, stoppable := o.live.claude[id]
			stoppable = stoppable && x.Get("backend") == "claude"
			for _, aid := range agents.ids {
				a := agents.m[aid]
				item := util.NewObj("id", aid)
				if a.label != nil {
					item.Set("label", *a.label)
				}
				item.Set("startedAt", a.startedAt)
				item.Set("stoppable", stoppable)
				list = append(list, item)
			}
			e.Set("backgroundAgents", list)
		}
		if p := o.sandboxPendingOfLocked(id); p != nil {
			e.Set("sandboxPending", p)
		}
		tabs = append(tabs, e)
	}
	st := util.NewObj("tabs", tabs, "activeTabId", o.activeTabID, "running", running, "queued", queued,
		"defaultPermissionMode", o.defaultPermMode, "codexNetwork", o.codexNetwork, "autoApprove", o.autoApprove,
		"sandbox", sbxStatus)
	if o.aiReviewOff {
		st.Set("aiReview", false)
	}
	if o.nomiAutoApprove != nil {
		st.Set("nomiAutoApprove", *o.nomiAutoApprove)
	}
	return st
}

// ListTabs = listTabs()。
func (o *Orchestrator) ListTabs() *util.Obj {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	st := o.listTabsLocked(sbxStatus)
	o.mu.Unlock()
	return st
}

type changedEffect struct {
	tabsSnap       *util.Obj
	startBroadcast bool
}

// merge：把后一次准备的效果并进来（较新的快照覆盖旧的；任何一次排上的广播都保留）。
// 同一路径上 prepareChangedLocked 调了两次时必须合并，丢掉 startBroadcast 会让广播永久停摆。
func (e *changedEffect) merge(next changedEffect) {
	if next.tabsSnap != nil {
		e.tabsSnap = next.tabsSnap
	}
	if next.startBroadcast {
		e.startBroadcast = true
	}
}

func (o *Orchestrator) prepareChangedLocked(sbxStatus string) changedEffect {
	if o.disposed {
		return changedEffect{}
	}
	o.persistLocked()
	var eff changedEffect
	if o.events.ListenerCount("tabs") > 0 {
		eff.tabsSnap = o.listTabsLocked(sbxStatus)
	}
	o.broadcastDirty = true
	if !o.broadcastRunning {
		o.broadcastRunning = true
		eff.startBroadcast = true
	}
	return eff
}

func (o *Orchestrator) startBroadcastLoop() {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				o.mu.Lock()
				o.broadcastRunning = false
				o.mu.Unlock()
				panic(r)
			}
		}()
		for {
			o.mu.Lock()
			if !o.broadcastDirty || o.disposed {
				o.broadcastRunning = false
				o.mu.Unlock()
				return
			}
			o.broadcastDirty = false
			o.mu.Unlock()

			o.post("harness.changed", o.State())
			o.post("harness.tabsChanged", o.ListTabs())
		}
	}()
}

func (o *Orchestrator) flushChanged(eff changedEffect) {
	if eff.startBroadcast {
		defer o.startBroadcastLoop()
	}
	if eff.tabsSnap != nil {
		o.events.Emit("tabs", eff.tabsSnap)
	}
}

// changed = changed()：落盘 + 'tabs' 事件 + 异步广播一次（锁外触发事件）。
func (o *Orchestrator) changed() {
	sbxStatus := o.SandboxStatus()
	o.mu.Lock()
	eff := o.prepareChangedLocked(sbxStatus)
	o.mu.Unlock()
	o.flushChanged(eff)
}
