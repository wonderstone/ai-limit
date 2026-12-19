package main

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/wonderstone/ai-limit/go-core/internal/model"
)

func (r report) window(label string, v, reset any, note string) {
	n, ok := model.Number(v)
	if !ok {
		return
	}
	if note == "" {
		note = fmt.Sprintf(r.t("(已用 %.0f%%)", "(used %.0f%%)"), 100-n)
	}
	r.print("  %s  %s  %s %s  %s", label, r.bar(n, true), r.t("剩余", "left"), r.bold(fmt.Sprintf("%.0f%%", n)), r.dim(note))
	if t := timestamp(reset); !t.IsZero() {
		r.print("  %s", r.dim(r.t("重置时间", "Resets at")+": "+r.reset(t)))
	}
}
func (r report) windows(p row, codex bool) {
	age := r.now.Sub(timestamp(p["observed_at"]))
	snap := codex && p["source"] == "snapshot"
	for i, key := range []string{"5h", "7d"} {
		label := r.t("5小时滚动窗", "5-hour window")
		minutes := 300.0
		if i == 1 {
			label = r.t("7天滚动窗  ", "7-day window ")
			minutes = 10080
		}
		if codex {
			w := model.Obj(p[[]string{"primary", "secondary"}[i]])
			if n, ok := model.Number(w["window_minutes"]); ok {
				minutes = n
				if i == 1 {
					label = fmt.Sprintf(r.t("%d天滚动窗  ", "%d-day window "), int(n)/1440)
					if n == 0 {
						label = r.t("周额度    ", "Weekly quota")
					}
				}
			}
		}
		t := timestamp(p[key+"_reset"])
		left := p[key+"_left"]
		note := ""
		if snap && minutes > 0 && age.Minutes() > minutes {
			if !t.IsZero() && !r.now.Before(t) {
				left = 100.
				note = r.t("(推断：已重置)", "(inferred: reset)")
				if i == 0 {
					note = r.t("(推断：CLI 无新记录，可能漏检 Cloud)", "(inferred: no new CLI usage; Cloud may be missed)")
				}
			} else if i == 0 {
				if t.IsZero() {
					r.print(r.t("  %s  快照已过期 (%.0fh 前)  →  https://chatgpt.com/codex/settings/usage\n", "  %s  snapshot expired (%.0fh ago)  →  https://chatgpt.com/codex/settings/usage\n"), label, age.Hours())
				} else {
					r.print("  %s  %s%s\n", label, r.t("快照已过期，预计 ", "snapshot expired, expected reset at "), r.reset(t))
				}
				continue
			}
		}
		r.window(label, left, p[key+"_reset"], note)
		if i == 0 || !codex {
			r.print("")
		}
		if i == 1 {
			if codex {
				r.codexGroups(p)
			}
			n, ok := model.Number(left)
			elapsed := minutes/60 - t.Sub(r.now).Hours()
			if ok && n < 100 && !t.IsZero() && elapsed > 0 {
				rate := (100 - n) / elapsed
				r.print(r.t("\n  📊 按当前速率 (%.1f%%/小时)，剩余 %.0f%% 约可用 %.0f 小时", "\n  📊 At current rate (%.1f%%/hr), %.0f%% left ≈ %.0f hrs"), rate, n, n/rate)
			}
		}
	}
}
func (r report) codexGroups(p row) {
	buckets := model.List(p["buckets"])
	if len(buckets) == 0 {
		return
	}
	r.print("\n  %s  %d groups / %d windows", r.t("Codex 额度组", "Codex quota groups"), len(model.List(p["groups"])), len(buckets))
	for _, v := range buckets {
		b := model.Obj(v)
		label := model.Text(model.First(b["display_name"], b["window"], "limit"))
		if g := model.Text(b["group_display_name"]); g != "" {
			label = g + " / " + label
		}
		n, ok := model.Number(b["remaining_percent"])
		used, _ := model.Number(b["used_percent"])
		if !ok {
			n = max(0, min(100, 100-used))
		}
		reset := "?"
		if t := timestamp(model.First(b["resets_at"], b["reset_time"])); !t.IsZero() {
			reset = r.reset(t)
		}
		r.print("  %-34.34s %s  %s %.0f%%  (%s %.0f%%)  ↻ %s", label, r.bar(n, true), r.t("剩余", "left"), n, r.t("已用", "used"), used, reset)
	}
}
func (r report) codex(p row) {
	r.title("CodeX (OpenAI GPT-5)")
	if p["available"] != true {
		switch p["source"] {
		case "no_access":
			r.print("  %s\n  %s", r.t("未检测到 Codex 权限", "No Codex access detected"), model.Text(p["error"]))
		case "session_expired":
			r.print("  %s", model.Text(p["error"]))
		default:
			if p["error"] != nil {
				r.print("  %s: %s", r.t("实时读取失败", "Live fetch failed"), model.Text(p["error"]))
			}
			r.print("%s", r.t("  （未找到 CodeX 数据）", "  (no CodeX data found)"))
		}
		return
	}
	source := model.Text(p["source"])
	label, info := r.t("实时", "live"), "codex app-server WebSocket"
	switch source {
	case "snapshot":
		label = r.t("本地快照", "snapshot")
		info = r.t("本地快照", "local snapshot") + " (~/.codex/sessions/)"
	case "web":
		label = r.t("实时(网页)", "live (web)")
		info = "chatgpt.com usage API  (" + r.t("浏览器登录态", "browser session") + ")"
	}
	r.print("  %s: %s  (%s)", r.t("数据时间", "Data time"), dt(timestamp(p["observed_at"])), label)
	r.print("  %s: %s", r.t("数据来源", "Source"), info)
	if source == "snapshot" && model.Truth(p["fallback_reason"]) {
		r.print("  %s: %v", r.t("实时读取失败", "Live fetch failed"), p["fallback_reason"])
	}
	plan := strings.ReplaceAll(model.Text(p["plan"]), "_", " ")
	start := true
	plan = strings.Map(func(c rune) rune {
		upper := start
		start = !unicode.IsLetter(c)
		if upper {
			return unicode.ToUpper(c)
		}
		return unicode.ToLower(c)
	}, plan)
	r.print("  %s: %s\n", r.t("套餐", "Plan"), r.bold(plan))
	r.windows(p, true)
}
func (r report) extra(name string, p row) {
	r.title(map[string]string{"deepseek": "DeepSeek API", "venice": "Venice API", "runninghub": "RunningHub", "cloudflare": "Cloudflare AI Gateway", "google": "Google (Antigravity)", "gemini": "Gemini App"}[name])
	if model.Truth(p["error"]) {
		r.failed(p)
		return
	}
	source := model.Text(p["source"])
	live, suffix := "api key live", "  (API key)"
	switch name {
	case "deepseek":
		source += " /user/balance"
	case "cloudflare":
		live = "browser live"
		suffix = ""
	case "gemini":
		live = "browser cookie live"
		suffix = "  (Chrome cookie)"
	case "google":
		live = "antigravity app live"
		if model.Obj(p["summary"])["quota_state"] == "unavailable" {
			live = "quota unavailable"
		} else if strings.Contains(source, "agy /usage") {
			live = "agy usage fallback"
		}
		suffix = "  (Antigravity CLI)"
	}
	r.print("  %s: %s  (%s)", r.t("数据时间", "Data time"), dt(timestamp(p["observed_at"])), live)
	r.print("  %s: %s%s\n", r.t("数据来源", "Source"), source, suffix)
	if name == "deepseek" || name == "venice" {
		status := r.t("余额不足", "insufficient")
		if p["available"] == true {
			status = r.t("可用", "available")
		}
		r.print("  %s: %s", r.t("可用状态", "Availability"), r.bold(status))
	}
	usd := func(n any) string { return r.money(n, "USD") }
	switch name {
	case "deepseek":
		for _, v := range model.List(p["balances"]) {
			b := model.Obj(v)
			c := model.Text(b["currency"])
			r.print("  %-4s %s: %s  |  %s: %s  |  %s: %s", c, r.t("总余额", "Total"), r.money(b["total_balance"], c), r.t("赠送", "Granted"), r.money(b["granted_balance"], c), r.t("充值", "Topped-up"), r.money(b["topped_up_balance"], c))
		}
	case "venice":
		if p["total_usd"] != nil {
			parts := []string{"USD " + usd(model.First(p["usd"], 0))}
			for _, f := range [][2]string{{"bundled_credits", r.t("套餐赠送", "Bundled")}, {"earned_credits", r.t("奖励", "Earned")}} {
				if model.Truth(p[f[0]]) {
					parts = append(parts, f[1]+" "+usd(p[f[0]]))
				}
			}
			r.print("  USD  %s: %s  |  %s", r.t("总余额", "Total"), usd(p["total_usd"]), strings.Join(parts, "  |  "))
		}
		if p["diem"] != nil {
			s := ""
			if pct := p["diem_remaining_percent"]; pct != nil {
				s = fmt.Sprintf("  (%s %v%%)", r.t("本轮剩余", "left this epoch"), pct)
			}
			r.print("  DIEM %s: %v%s", r.t("余额", "Balance"), p["diem"], s)
		}
	case "runninghub":
		if n, ok := model.Number(p["remain_points"]); ok {
			r.print("  %s: %s  (≈¥%s)", r.t("积分", "Points"), commas(fmt.Sprintf("%.1f", n)), commas(fmt.Sprintf("%.2f", n/100)))
			if t := timestamp(p["points_next_expiry"]); !t.IsZero() {
				amount, _ := model.Number(p["points_expiring_next"])
				cached := ""
				if p["points_expiry_source"] == "cached" {
					cached = r.t("  (缓存)", "  (cached)")
				}
				r.print("  %s: %s  %s %s%s", r.t("积分到期", "Points expire"), dt(t), r.t("到期", "expiring"), commas(fmt.Sprintf("%.1f", amount)), cached)
			}
		}
		if p["remain_money"] != nil {
			r.print("  %s: %s  (%s)", r.t("钱包", "Wallet"), r.money(p["remain_money"], model.Text(model.First(p["currency"], "USD"))), r.t("企业级 API 按量扣费", "enterprise API usage"))
		}
		if p["current_task_counts"] != nil {
			r.print("  %s %v", r.t("运行中任务", "Running tasks"), p["current_task_counts"])
		}
	case "cloudflare":
		for _, v := range model.List(p["accounts"]) {
			a := model.Obj(v)
			shown := "?"
			if a["balance_usd"] != nil {
				shown = usd(a["balance_usd"])
			}
			r.print("  %v\n    %s: %s", model.First(a["account_name"], a["account_id"]), r.t("余额", "Credits"), shown)
			if a["spending_limit_enabled"] == true {
				r.print("    %s: %v / %v", r.t("花费上限", "Spending limit"), a["spending_limit_amount"], a["spending_limit_period"])
			}
			if model.Truth(a["auto_topup_amount_usd"]) {
				r.print("    %s: %s @ %s", r.t("自动充值", "Auto top-up"), usd(a["auto_topup_amount_usd"]), usd(model.First(a["auto_topup_threshold_usd"], 0)))
			}
		}
	case "gemini", "google":
		r.google(p, name == "gemini")
	}
}
func pct(v any) string {
	if n, ok := model.Number(v); ok {
		return fmt.Sprintf("%.0f%%", n)
	}
	return "?"
}
func (r report) google(p row, gemini bool) {
	s := model.Obj(p["summary"])
	summary := pct(s["remaining_percent"])
	count := model.First(s["bucket_count"], 0)
	if gemini {
		r.print("  %s: %s %s / %s %s  |  %s: %v  |  %s: %v", r.t("保守汇总", "Conservative summary"), r.t("已用", "used"), pct(s["used_percent"]), r.t("剩余", "left"), summary, r.t("额度项", "quota items"), count, r.t("模型", "models"), model.First(s["model_count"], 0))
	} else {
		groups := ""
		if s["group_count"] != nil {
			groups = fmt.Sprintf("  |  %s: %v", r.t("组", "groups"), s["group_count"])
		}
		r.print("  %s: %s  |  %s: %v%s", r.t("保守汇总", "Conservative summary"), summary, r.t("额度窗口", "quota windows"), count, groups)
		m := model.Obj(p["primary"])
		r.print("  %s: %v", r.t("主参考模型", "Primary reference model"), model.First(m["model_id"], m["display_name"], "?"))
	}
	if t := timestamp(s["reset_time"]); !t.IsZero() {
		r.print("  %s: %s", r.t("重置时间", "Resets at"), r.reset(t))
	} else if s["reset_text"] != nil {
		r.print("  %s: %v", r.t("重置时间", "Resets at"), s["reset_text"])
	}
	if p["unavailable_reason"] != nil {
		r.print("  ⚠️  %s: %v", r.t("Usage 页未返回额度", "Usage page did not return quota"), p["unavailable_reason"])
	}
	if a := model.Obj(p["antigravity"]); a["limited"] == true {
		note := r.t("重置时间未知", "reset time unknown")
		if model.Truth(a["reset_in"]) {
			note = r.t("日志显示还需 ", "log reset in ") + model.Text(a["reset_in"])
		} else if t := timestamp(a["reset_time"]); !t.IsZero() {
			note = r.t("重置于 ", "resets at ") + r.reset(t)
		}
		r.print("  ⚠️  %s: %v  |  %s", r.t("Antigravity CLI 已触发额度限制", "Antigravity CLI quota is exhausted"), model.First(a["model_label"], "Antigravity CLI"), note)
	}
	buckets := func(items []any, group bool) {
		for _, v := range items {
			b := model.Obj(v)
			n, _ := model.Number(b["remaining_percent"])
			text := pct(b["remaining_percent"])
			label := model.First(b["model_id"], "?")
			width := 28
			indent := "  "
			if group || gemini {
				label = model.First(b["display_name"], b["window"], "?")
				if group {
					width = 17
					indent = "    "
				}
				if gemini && b["used_percent"] != nil {
					text = r.t("已用 ", "used ") + pct(b["used_percent"]) + r.t(" / 剩余 ", " / left ") + text
				}
				if b["disabled"] == true {
					text += r.t("  (不适用)", "  (disabled)")
				}
				if t := timestamp(b["reset_time"]); !t.IsZero() {
					text += "  ↻ " + r.reset(t)
				} else if model.Truth(b["reset_text"]) {
					text += "  ↻ " + model.Text(b["reset_text"])
				}
			}
			r.print("%s%-*s %s  %s", indent, width, label, r.bar(n, false), text)
		}
	}
	if groups := model.List(p["groups"]); len(groups) > 0 {
		r.print("\n  %s", r.t("Antigravity 额度组", "Antigravity quota groups"))
		for _, v := range groups {
			g := model.Obj(v)
			r.print("  %v", model.First(g["display_name"], "?"))
			buckets(model.List(g["buckets"]), true)
		}
	} else if items := model.List(p["buckets"]); len(items) > 0 {
		title := r.t("Antigravity 模型", "Antigravity models")
		if gemini {
			title = r.t("Gemini App 额度", "Gemini App quota")
		}
		r.print("\n  %s", title)
		buckets(items, false)
	}
	if items := model.List(p["models"]); len(items) > 0 {
		r.print("\n  %s", r.t("Gemini App 模型入口", "Gemini App model entries"))
		for _, v := range items[:min(8, len(items))] {
			m := model.Obj(v)
			r.print("  %-18s %s", model.First(m["display_name"], m["label"], m["model_id"], "?"), model.Text(m["description"]))
		}
	}
}
