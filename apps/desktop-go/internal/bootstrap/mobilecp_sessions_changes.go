package bootstrap

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func (m *mobilecpSessionSource) Changes(ctx context.Context, id string) (mobilecp.SessionChanges, error) {
	if err := ctx.Err(); err != nil {
		return mobilecp.SessionChanges{}, err
	}
	cwd, pname, ok := m.resolveSafeSessionCwd(id)
	if !ok {
		return mobilecp.SessionChanges{}, mobilecp.ErrSessionNotFound
	}
	if cwd == "" {
		return mobilecp.SessionChanges{
			Available: false,
			Project:   pname,
			Files:     []mobilecp.ChangedFile{},
			Reason:    "no-project",
		}, nil
	}
	gd := cli.GitDiff(cwd)
	if gd == nil || !util.Truthy(gd.Get("ok")) {
		reason := "not-git"
		if gd != nil {
			if e := util.Str(gd.Get("error")); e != "" {
				reason = e
			}
		}
		return mobilecp.SessionChanges{
			Available: false,
			Project:   pname,
			Files:     []mobilecp.ChangedFile{},
			Reason:    reason,
		}, nil
	}
	branch := ""
	if br := cli.GitBranch(cwd); br != nil {
		branch = util.Str(br.Get("branch"))
		if branch == "" {
			if det := util.Str(br.Get("detached")); det != "" {
				branch = "HEAD@" + det
			}
		}
	}
	statusText := util.Str(gd.Get("status"))
	diffText := util.Str(gd.Get("diff"))
	truncated := util.Truthy(gd.Get("truncated"))
	statusMap := parsePorcelainStatus(statusText)
	patches := splitUnifiedDiffByFile(diffText)
	numstatObj, _ := gd.Get("numstat").(*util.Obj)
	headStats, _ := numstatObj.Get("head").(*util.Obj)

	files := make([]mobilecp.ChangedFile, 0, len(statusMap))
	seenPath := map[string]bool{}
	totalAdd, totalDel := 0, 0
	for _, entry := range statusMap {
		seenPath[entry.path] = true
		add, del := 0, 0
		if headStats != nil {
			if st, ok := headStats.Get(entry.path).(*util.Obj); ok {
				a, _ := util.Num(st.Get("added"))
				r, _ := util.Num(st.Get("removed"))
				add, del = int(a), int(r)
			}
		}
		patch := patches[entry.path]
		if add == 0 && del == 0 && patch != "" {
			add, del = countPatchLines(patch)
		}
		totalAdd += add
		totalDel += del
		files = append(files, mobilecp.ChangedFile{
			Path:      entry.path,
			Status:    entry.status,
			Additions: add,
			Deletions: del,
			Patch:     patch,
		})
	}
	for path, patch := range patches {
		if seenPath[path] {
			continue
		}
		add, del := countPatchLines(patch)
		totalAdd += add
		totalDel += del
		files = append(files, mobilecp.ChangedFile{
			Path:      path,
			Status:    "M",
			Additions: add,
			Deletions: del,
			Patch:     patch,
		})
	}
	return mobilecp.SessionChanges{
		Available: true,
		Branch:    branch,
		Project:   pname,
		Additions: totalAdd,
		Deletions: totalDel,
		Files:     files,
		Truncated: truncated,
	}, nil
}

type statusPath struct {
	path   string
	status string
}

func parsePorcelainStatus(raw string) []statusPath {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	out := make([]statusPath, 0, len(lines))
	for _, line := range lines {
		if len(line) < 4 {
			continue
		}
		xy := line[:2]
		path := strings.TrimSpace(line[3:])
		if idx := strings.LastIndex(path, " -> "); idx >= 0 {
			path = strings.TrimSpace(path[idx+4:])
		}
		path = strings.Trim(path, `"`)
		if path == "" {
			continue
		}
		st := "M"
		switch {
		case xy == "??":
			st = "?"
		case strings.Contains(xy, "A"):
			st = "A"
		case strings.Contains(xy, "D"):
			st = "D"
		case strings.Contains(xy, "R"):
			st = "R"
		}
		out = append(out, statusPath{path: path, status: st})
	}
	return out
}

func splitUnifiedDiffByFile(raw string) map[string]string {
	out := map[string]string{}
	if strings.TrimSpace(raw) == "" {
		return out
	}
	lines := strings.Split(raw, "\n")
	var curPath string
	var curLines []string
	flush := func() {
		if curPath != "" && len(curLines) > 0 {
			out[curPath] = strings.Join(curLines, "\n")
		}
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			curLines = []string{line}
			curPath = parseDiffGitPath(line)
			continue
		}
		if curPath != "" {
			curLines = append(curLines, line)
		}
	}
	flush()
	return out
}

func parseDiffGitPath(header string) string {
	// diff --git a/path/to/file b/path/to/file
	if idx := strings.LastIndex(header, " b/"); idx >= 0 {
		return strings.Trim(strings.TrimSpace(header[idx+3:]), `"`)
	}
	return ""
}

func countPatchLines(patch string) (add, del int) {
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			add++
		} else if strings.HasPrefix(line, "-") {
			del++
		}
	}
	return add, del
}

// ---- 结构化 Trace 与消息图片提取辅助函数 ----

func extractTraceFromManagedJSON(raw []byte) (trace []mobilecp.TraceItem, durationMs int64, stopped bool) {
	if len(raw) == 0 {
		return nil, 0, false
	}
	var m struct {
		DurationMs float64           `json:"durationMs"`
		Stopped    bool              `json:"stopped"`
		Trace      []json.RawMessage `json:"trace"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil, 0, false
	}
	durationMs = int64(m.DurationMs)
	stopped = m.Stopped
	for _, item := range m.Trace {
		var obj map[string]any
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		if ti, ok := mapTraceObj(obj); ok {
			trace = append(trace, ti)
		}
	}
	trace = reduceTraceItems(trace, true, stopped)
	return trace, durationMs, stopped
}

func mapTraceObj(obj map[string]any) (mobilecp.TraceItem, bool) {
	if obj == nil {
		return mobilecp.TraceItem{}, false
	}
	strOf := func(k string) string {
		v, _ := obj[k].(string)
		return v
	}
	numOf := func(k string) int64 {
		switch v := obj[k].(type) {
		case float64:
			return int64(v)
		case int64:
			return v
		case int:
			return int64(v)
		case json.Number:
			n, _ := v.Int64()
			return n
		}
		return 0
	}
	typ := strOf("type")
	switch typ {
	case "thinking":
		// 子代理的零碎思考不混入主时间线
		if strOf("parentId") != "" {
			return mobilecp.TraceItem{}, false
		}
		txt := strings.TrimSpace(strOf("text"))
		if txt == "" {
			return mobilecp.TraceItem{}, false
		}
		at, end := numOf("at"), numOf("endedAt")
		dur := int64(0)
		if end > at && at > 0 {
			dur = end - at
		}
		return mobilecp.TraceItem{
			Kind:       "thinking",
			Detail:     clipRunes(txt, 2400),
			At:         at,
			EndedAt:    end,
			DurationMs: dur,
		}, true
	case "tool":
		name := strOf("name")
		title := strOf("title")
		detail := strOf("detail")
		if title == "" {
			title = detail
		}
		input := anyToString(obj["input"])
		output := anyToString(obj["output"])
		at, end := numOf("at"), numOf("endedAt")
		dur := int64(0)
		if end > at && at > 0 {
			dur = end - at
		}
		return mobilecp.TraceItem{
			ID:         strOf("id"),
			Kind:       "tool",
			Name:       name,
			Title:      clipRunes(title, 200),
			Detail:     clipRunes(detail, 800),
			Input:      clipRunes(input, 2000),
			Output:     clipRunes(output, 3200),
			Status:     normalizeTraceStatus(strOf("status")),
			At:         at,
			EndedAt:    end,
			DurationMs: dur,
		}, true
	case "plan":
		md := strings.TrimSpace(strOf("markdown"))
		if md == "" {
			if rawEntries, err := json.Marshal(obj["entries"]); err == nil && len(rawEntries) > 2 {
				md = string(rawEntries)
			}
		}
		if md == "" {
			return mobilecp.TraceItem{}, false
		}
		return mobilecp.TraceItem{
			ID:     strOf("planId"),
			Kind:   "plan",
			Title:  "Plan",
			Detail: clipRunes(md, 2400),
			At:     numOf("at"),
		}, true
	case "agent-text", "agent-input":
		return mobilecp.TraceItem{}, false
	}
	return mobilecp.TraceItem{}, false
}

// reduceTraceItems 将存储的原始事件流（start + done/error、分段思考、计划更新）按桌面端 toolTrace/reduce.ts 规则归并：
// 同一工具调用合并为一条并计算耗时；相邻 thinking 合并；settled=true 时把悬空 running 收口为终态。
func reduceTraceItems(raw []mobilecp.TraceItem, settled bool, stopped bool) []mobilecp.TraceItem {
	if len(raw) == 0 {
		return raw
	}
	entries := make([]mobilecp.TraceItem, 0, len(raw))
	byKey := map[string]int{}
	planByKey := map[string]int{}
	running := make([]int, 0, 8)

	removeRunning := func(idx int) {
		for i, r := range running {
			if r == idx {
				running = append(running[:i], running[i+1:]...)
				return
			}
		}
	}

	mergeToolFields := func(dst *mobilecp.TraceItem, src mobilecp.TraceItem) {
		if src.Name != "" && (dst.Name == "" || dst.Name == "tool") {
			dst.Name = src.Name
		}
		if src.Title != "" && dst.Title == "" {
			dst.Title = src.Title
		}
		if src.Detail != "" && dst.Detail == "" {
			dst.Detail = src.Detail
		}
		if src.Input != "" && dst.Input == "" {
			dst.Input = src.Input
		}
		if src.Output != "" {
			dst.Output = src.Output
		}
		if dst.At == 0 && src.At > 0 {
			dst.At = src.At
		}
		if src.EndedAt > 0 {
			dst.EndedAt = src.EndedAt
		} else if src.At > 0 && dst.EndedAt == 0 && src.Status != "running" {
			dst.EndedAt = src.At
		}
		if src.DurationMs > 0 {
			dst.DurationMs = src.DurationMs
		} else if dst.EndedAt > dst.At && dst.At > 0 {
			dst.DurationMs = dst.EndedAt - dst.At
		}
	}

	for _, ev := range raw {
		switch ev.Kind {
		case "thinking":
			txt := strings.TrimSpace(ev.Detail)
			if txt == "" {
				continue
			}
			if n := len(entries); n > 0 && entries[n-1].Kind == "thinking" {
				prev := &entries[n-1]
				prev.Detail = clipRunes(prev.Detail+"\n"+txt, 2400)
				if ev.EndedAt > prev.EndedAt {
					prev.EndedAt = ev.EndedAt
				} else if ev.At > prev.EndedAt {
					prev.EndedAt = ev.At
				}
				if prev.At == 0 {
					prev.At = ev.At
				}
				if prev.EndedAt > prev.At && prev.At > 0 {
					prev.DurationMs = prev.EndedAt - prev.At
				}
				if ev.Status == "running" {
					prev.Status = "running"
				}
				continue
			}
			if ev.Status == "" {
				ev.Status = "done"
			}
			entries = append(entries, ev)

		case "plan":
			key := strings.TrimSpace(ev.ID)
			if key == "" {
				key = "default"
			}
			if idx, ok := planByKey[key]; ok {
				if ev.At == 0 {
					ev.At = entries[idx].At
				}
				entries[idx] = ev
			} else {
				planByKey[key] = len(entries)
				entries = append(entries, ev)
			}

		case "tool":
			key := strings.TrimSpace(ev.ID)
			if key == "" {
				key = strings.TrimSpace(ev.Detail)
			}
			if ev.Status == "running" {
				if key != "" {
					if idx, ok := byKey[key]; ok {
						mergeToolFields(&entries[idx], ev)
						continue
					}
				}
				idx := len(entries)
				entries = append(entries, ev)
				if key != "" {
					byKey[key] = idx
				}
				running = append(running, idx)
				continue
			}
			// done / error
			target := -1
			if key != "" {
				if idx, ok := byKey[key]; ok {
					target = idx
				}
			}
			if target < 0 {
				for i := len(running) - 1; i >= 0; i-- {
					r := running[i]
					if ev.Name == "tool" || ev.Name == "" || entries[r].Name == ev.Name {
						target = r
						break
					}
				}
			}
			if target >= 0 {
				entries[target].Status = ev.Status
				mergeToolFields(&entries[target], ev)
				removeRunning(target)
			} else {
				idx := len(entries)
				entries = append(entries, ev)
				if key != "" {
					byKey[key] = idx
				}
			}

		default:
			entries = append(entries, ev)
		}
	}

	if settled {
		fallback := "done"
		if stopped {
			fallback = "error"
		}
		for i := range entries {
			if entries[i].Status == "running" {
				entries[i].Status = fallback
			}
		}
	}
	return entries
}

func anyToString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

func normalizeTraceStatus(s string) string {
	switch s {
	case "start", "running":
		return "running"
	case "error", "failed", "denied":
		return "error"
	case "done", "completed":
		return "done"
	default:
		return "done"
	}
}

func convRuntimeTraceItems(st cr.SessionState) []mobilecp.TraceItem {
	var out []mobilecp.TraceItem
	if th := strings.TrimSpace(st.Thinking); th != "" {
		status := "done"
		if st.ThinkingActive {
			status = "running"
		}
		out = append(out, mobilecp.TraceItem{
			ID:     "live-thinking",
			Kind:   "thinking",
			Detail: clipRunes(th, 2400),
			Status: status,
		})
	}
	for _, tr := range st.Trace {
		switch tr.Kind {
		case "thinking":
			if tr.Detail == "" && tr.Summary == "" {
				continue
			}
			txt := tr.Detail
			if txt == "" {
				txt = tr.Summary
			}
			dur := int64(0)
			if tr.EndedAt > tr.At && tr.At > 0 {
				dur = tr.EndedAt - tr.At
			}
			out = append(out, mobilecp.TraceItem{
				ID:         tr.ID,
				Kind:       "thinking",
				Detail:     clipRunes(txt, 2400),
				Status:     normalizeTraceStatus(tr.Status),
				At:         tr.At,
				EndedAt:    tr.EndedAt,
				DurationMs: dur,
			})
		case "tool":
			dur := int64(0)
			if tr.EndedAt > tr.At && tr.At > 0 {
				dur = tr.EndedAt - tr.At
			}
			out = append(out, mobilecp.TraceItem{
				ID:         tr.ID,
				Kind:       "tool",
				Name:       tr.Tool,
				Title:      clipRunes(tr.Summary, 200),
				Input:      clipRunes(tr.Detail, 2000),
				Output:     clipRunes(tr.Output, 3200),
				Status:     normalizeTraceStatus(tr.Status),
				At:         tr.At,
				EndedAt:    tr.EndedAt,
				DurationMs: dur,
			})
		case "plan":
			out = append(out, mobilecp.TraceItem{
				ID:     tr.ID,
				Kind:   "plan",
				Title:  "Plan",
				Detail: clipRunes(tr.Detail, 2400),
				At:     tr.At,
			})
		case "agent":
			out = append(out, mobilecp.TraceItem{
				ID:     tr.ID,
				Kind:   "agent",
				Name:   tr.Tool,
				Title:  clipRunes(tr.Summary, 200),
				Detail: clipRunes(tr.Detail, 1600),
				Status: normalizeTraceStatus(tr.Status),
				At:     tr.At,
			})
		}
	}
	return reduceTraceItems(out, !isStreamingPhase(st.Phase), false)
}

func convPartialMessage(cid string, st cr.SessionState) (mobilecp.HistoryMessage, bool) {
	if !isStreamingPhase(st.Phase) {
		return mobilecp.HistoryMessage{}, false
	}
	trace := convRuntimeTraceItems(st)
	if st.Partial == "" && len(trace) == 0 {
		return mobilecp.HistoryMessage{}, false
	}
	return mobilecp.HistoryMessage{
		ID:        partialMessageID(cid),
		Role:      "assistant",
		Text:      clipRunes(st.Partial, mobilecpTextLimit),
		Trace:     trace,
		Timestamp: time.Now().UnixMilli(),
		Partial:   true,
	}, true
}

func traceFingerprint(items []mobilecp.TraceItem) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	for _, it := range items {
		b.WriteString(it.Kind)
		b.WriteByte(':')
		b.WriteString(it.ID)
		b.WriteByte(':')
		b.WriteString(it.Name)
		b.WriteByte(':')
		b.WriteString(it.Status)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(len(it.Detail) + len(it.Output)))
		b.WriteByte(';')
	}
	return b.String()
}

func extractMessageImagesFromRaw(rawImages []json.RawMessage) []mobilecp.MessageImage {
	if len(rawImages) == 0 {
		return nil
	}
	var out []mobilecp.MessageImage
	for _, item := range rawImages {
		var s string
		if json.Unmarshal(item, &s) == nil {
			s = strings.TrimSpace(s)
			if strings.HasPrefix(s, "chat-asset://images/") {
				out = append(out, mobilecp.MessageImage{URL: s})
			} else if strings.HasPrefix(s, "data:image/") && len(s) <= 32<<10 {
				out = append(out, mobilecp.MessageImage{Thumb: s})
			}
			continue
		}
		var obj struct {
			URL    string `json:"url"`
			Mime   string `json:"mime"`
			Thumb  string `json:"thumb"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		}
		if json.Unmarshal(item, &obj) != nil {
			continue
		}
		thumb := obj.Thumb
		if len(thumb) > 32<<10 {
			thumb = ""
		}
		if obj.URL != "" || thumb != "" {
			out = append(out, mobilecp.MessageImage{
				URL:    obj.URL,
				Mime:   obj.Mime,
				Width:  obj.Width,
				Height: obj.Height,
				Thumb:  thumb,
			})
		}
	}
	return out
}

func extractMessageImagesFromTab(arr []any) []mobilecp.MessageImage {
	if len(arr) == 0 {
		return nil
	}
	var out []mobilecp.MessageImage
	for _, raw := range arr {
		obj, _ := raw.(*util.Obj)
		if obj == nil {
			continue
		}
		url := util.Str(obj.Get("url"))
		thumb := util.Str(obj.Get("thumb"))
		if len(thumb) > 32<<10 {
			thumb = ""
		}
		if url == "" && thumb == "" {
			continue
		}
		w, _ := util.Num(obj.Get("width"))
		h, _ := util.Num(obj.Get("height"))
		out = append(out, mobilecp.MessageImage{
			URL:    url,
			Mime:   util.Str(obj.Get("mime")),
			Width:  int(w),
			Height: int(h),
			Thumb:  thumb,
		})
	}
	return out
}

func (m *mobilecpSessionSource) upsertTabLiveTrace(sid string, item mobilecp.TraceItem) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tabLiveTraces == nil {
		m.tabLiveTraces = map[string][]mobilecp.TraceItem{}
	}
	list := m.tabLiveTraces[sid]
	for i := range list {
		if (item.ID != "" && list[i].ID == item.ID) || (item.Kind == "thinking" && list[i].Kind == "thinking") {
			list[i] = item
			m.tabLiveTraces[sid] = list
			return true
		}
	}
	list = append(list, item)
	m.tabLiveTraces[sid] = list
	return true
}
