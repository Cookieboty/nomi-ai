package pendingevents

import (
	"context"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Register 接上事件总线的 pending.offer，并挂 nav.takePending：
// 取走 nav 组留着的事件；是对话导航事件时返回 { event }，否则 null。
func Register(r *contract.Router, p *Pending) {
	r.Pending = p.Offer
	contract.CallTyped(r, gen.ProcNavTakePending, func(context.Context, contract.Caller, gen.NavTakePendingInputT) (gen.NavTakePendingOutputT, error) {
		return contract.Transcode[gen.NavTakePendingOutputT](TakeNav(p))
	})
}

// TakeNav = nav.takePending 的处理函数体
func TakeNav(p *Pending) any {
	e := p.Take("nav")
	if e != nil && IsChatNavEvent(e.Event) {
		return util.NewObj("event", e.Event)
	}
	return nil
}
