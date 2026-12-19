package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wonderstone/ai-limit/go-core/internal/engine"
	"github.com/wonderstone/ai-limit/go-core/internal/model"
	"github.com/wonderstone/ai-limit/go-core/internal/store"
)

type row = model.Object
type report struct {
	out       io.Writer
	zh, color bool
	now       time.Time
}

func (r report) t(zh, en string) string {
	if r.zh {
		return zh
	}
	return en
}
func (r report) print(s string, args ...any) { fmt.Fprintf(r.out, s+"\n", args...) }
func (r report) style(code, s string) string {
	if r.color {
		return "\x1b[" + code + "m" + s + "\x1b[0m"
	}
	return s
}
func (r report) bold(s string) string { return r.style("1", s) }
func (r report) dim(s string) string  { return r.style("2", s) }
func (r report) sep()                 { r.print("\n%s", r.dim(strings.Repeat("─", 52))) }
func (r report) title(s string) {
	r.sep()
	pad := 52 - len([]rune(s))
	r.print("%s\n", r.bold(strings.Repeat(" ", pad/2)+s+strings.Repeat(" ", pad-pad/2)))
}
func (r report) bar(n float64, quota bool) string {
	filled := int(math.RoundToEven(max(0, min(100, n)) / 100 * 20))
	c := "1"
	if quota {
		c = "32"
		if n < 20 {
			c = "33"
		}
		if n < 10 {
			c = "31"
		}
	}
	return r.style(c, strings.Repeat("█", filled)) + r.dim(strings.Repeat("░", 20-filled))
}
func tokens(n int64) string {
	if n >= 1e6 {
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fK", float64(n)/1000)
	}
	return strconv.FormatInt(n, 10)
}
func commas(s string) string {
	left, right, has := strings.Cut(s, ".")
	sign := ""
	if strings.HasPrefix(left, "-") {
		left = left[1:]
		sign = "-"
	}
	for i := len(left) - 3; i > 0; i -= 3 {
		left = left[:i] + "," + left[i:]
	}
	if has {
		left += "." + right
	}
	return sign + left
}
func (r report) money(v any, currency string) string {
	n, ok := model.Amount(v)
	if !ok {
		return r.t("未知", "Unknown")
	}
	s := commas(fmt.Sprintf("%.2f", n))
	switch currency {
	case "USD":
		return "$" + s
	case "CNY":
		return "CNY " + s
	case "":
		return r.t("币种未知", "Unknown currency")
	}
	return s + " " + currency
}
func dt(t time.Time) string { return t.Local().Format("01-02 15:04 MST") }
func (r report) weekday(t time.Time) string {
	return r.t("周"+string([]rune("日一二三四五六")[t.Weekday()]), t.Format("Mon"))
}
func timestamp(v any) time.Time {
	if n, ok := model.Number(v); ok {
		return time.Unix(int64(n), 0)
	}
	return model.Time(v)
}
func (r report) reset(t time.Time) string {
	t = t.Local()
	today := r.now.Local()
	day := func(d time.Time) int {
		return int(time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC).Unix() / 86400)
	}
	monday := func(d time.Time) int { return day(d) - (int(d.Weekday())+6)%7 }
	week := monday(t) - monday(today)
	wd := r.weekday(t)
	switch day(t) - day(today) {
	case 0:
		wd = r.t("今天  ", "today   ")
	case 1:
		wd = r.t("明天  ", "tomorrow")
	case 2:
		wd = r.t("后天  ", "2 days  ")
	default:
		if week == 7 {
			wd = r.t("下"+wd, "next "+wd)
		} else if week > 7 {
			return r.t(t.Format("01月02日"), t.Format("Jan 2")) + t.Format(" 15:04 MST")
		} else {
			wd = r.t(wd+"  ", fmt.Sprintf("%-8s", wd))
		}
	}
	return wd + " " + dt(t)
}
func share(n float64) string {
	if n < 1 {
		return "<1%"
	}
	return fmt.Sprintf("%.0f%%", n)
}
func (r report) claude(totals map[string]*model.Tokens, since time.Time, days int, detail bool, p row) {
	r.title("Claude Code")
	r.print("  %s", r.dim(fmt.Sprintf(r.t("统计自: %s  (近 %d 天)", "Since: %s  (last %d days)"), dt(since), days)))
	if len(totals) == 0 {
		r.print("%s", r.t("  （该时间段无记录）", "  (no records in this period)"))
		return
	}
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(totals)), func(s string) bool { return s == "<synthetic>" })
	var out, in int64
	width := 0
	for _, name := range names {
		d := totals[name]
		out += d.Output
		in += d.Input + d.CacheCreate
		width = max(width, len(strings.ReplaceAll(name, "claude-", "")))
	}
	ratio := len(names) > 1 && out > 0
	if detail {
		for _, name := range names {
			d := totals[name]
			total := d.Input + d.CacheRead + d.CacheCreate
			pct := float64(d.CacheRead) * 100 / float64(max(1, total))
			part := ""
			if ratio {
				part = fmt.Sprintf(r.t("  (占总输出 %s)", "  (%s of total output)"), share(float64(d.Output)*100/float64(out)))
			}
			r.print("  %s", name)
			r.print("    %s: %s", r.t("调用次数", "Calls"), commas(strconv.Itoa(d.Calls)))
			r.print(r.t("    输入合计: %8s  (缓存命中 %.0f%%)", "    Input: %8s  (cache hit %.0f%%)"), tokens(total), pct)
			r.print("    %s: %8s%s", r.t("输出合计", "Output"), tokens(d.Output), part)
			if n := len(d.Days); n > 0 {
				r.print(r.t("    日均输出: %8s  (共 %d 天有记录)", "    Daily avg: %8s  (%d days recorded)"), tokens(d.Output/int64(n)), n)
			}
			r.print("")
		}
	}
	r.print("  %s: %s  |  %s: %s", r.t("总输出", "Total output"), r.bold(tokens(out)), r.t("净输入(非缓存)", "Net input (non-cache)"), r.bold(tokens(in)))
	if ratio {
		r.print("\n  %s", r.bold(r.t("输出占比", "Output share")))
		slices.SortStableFunc(names, func(a, b string) int { return int(totals[b].Output - totals[a].Output) })
		for _, name := range names {
			pct := float64(totals[name].Output) * 100 / float64(out)
			r.print("  %-*s  %s  %s", width, strings.ReplaceAll(name, "claude-", ""), r.bar(pct, false), share(pct))
		}
	}
	r.print("\n  %s  %s", r.bold(r.t("实时额度", "Live quota")), r.dim(r.t("(与 --days 统计范围无关)", "(independent of --days range)")))
	if p["available"] != true {
		r.failed(p)
		r.print("  →  https://claude.ai/settings/usage  (%s)", r.t("Cmd+双击打开", "Cmd+double-click to open"))
		return
	}
	r.print("  %s\n", r.dim(r.t("数据来源: claude.ai usage API  (浏览器登录态)", "Source: claude.ai usage API  (browser session)")))
	r.windows(p, false)
	for _, v := range model.List(p["weekly_models"]) {
		m := model.Obj(v)
		r.window(model.Text(m["model"])+r.t(" 本周", " weekly"), m["remaining_percent"], m["reset_time"], "")
		r.print("")
	}
}
func (r report) failed(p row) {
	r.print("  ⚠️  %s: %s", r.t("读取失败", "Failed to fetch"), model.Text(p["error"]))
}
func (r report) credits(records model.Records) {
	r.print("\n  %s", r.bold(r.t("API 余额", "API credits")))
	for _, name := range []string{"openai", "claude"} {
		c := records[name]
		if c == nil {
			continue
		}
		a, o := model.Obj(c["account_identity"]), model.Obj(c["organization_identity"])
		label := "Claude API"
		if name == "openai" {
			label = "OpenAI API"
		}
		parts := []string{}
		for _, v := range []any{a["label"], model.First(o["name"], o["id"])} {
			if s := model.Text(v); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) == 0 {
			parts = append(parts, r.t("未知账号", "Unknown account"))
		}
		r.print("  %s  %s", r.bold(label), r.dim(strings.Join(parts, " · ")))
		r.print("    %s: %v / %v", r.t("状态", "Status"), c["status"], model.First(c["error_code"], c["binding_status"]))
		currency := strings.ToUpper(model.Text(c["currency"]))
		for _, f := range [][2]string{{"promotional_balance", r.t("赠金", "Promotional")}, {"purchased_balance", r.t("购买余额", "Purchased")}, {"total", r.t("总额", "Total")}} {
			r.print("    %s: %s", f[1], r.money(c[f[0]], currency))
		}
		unknown := r.t("未知", "Unknown")
		r.print("    %s: %v", r.t("来源更新时间", "Source updated"), model.First(c["source_updated_at"], unknown))
		r.print("    %s", model.Text(c["billing_url"]))
		for _, v := range model.List(c["grants"]) {
			g := model.Obj(v)
			r.print("      %v: %s · %s %v", model.First(g["name"], r.t("赠金", "Grant")), r.money(g["remaining"], currency), r.t("到期", "expires"), model.First(g["expires_at"], unknown))
		}
	}
}
func run(ctx context.Context, args []string, out, stderr io.Writer, color bool) int {
	r := report{out: out, zh: model.Lang() == "zh", color: color, now: time.Now()}
	flags := flag.NewFlagSet("ai-limit", flag.ContinueOnError)
	flags.SetOutput(stderr)
	days := flags.Int("days", 7, r.t("统计最近 N 天（默认 7）", "show last N days"))
	all := flags.Bool("all", false, r.t("统计全部历史（忽略 --days）", "show all history (overrides --days)"))
	detail := flags.Bool("detail", false, r.t("展示每个模型的详细 token 统计", "show per-model token breakdown"))
	asJSON := flags.Bool("json", false, r.t("输出额度 JSON", "output the quota JSON response"))
	localOnly := flags.Bool("local-only", false, "use local observations without live collectors")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		flags.Usage()
		return 2
	}
	since := r.now.UTC().AddDate(0, 0, -*days)
	if *all {
		since = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		*days = int(r.now.Sub(since).Hours() / 24)
	}
	cfg := engine.DefaultConfig()
	if cfg.Home == "" {
		return 1
	}
	registry := engine.NewLiveRegistry
	if *localOnly {
		registry = engine.LocalRegistry
	}
	e := engine.New(cfg, registry(cfg))
	defer e.Close()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	q := e.Quota(ctx, false, false)
	if ctx.Err() != nil {
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if enc.Encode(q) != nil {
			return 1
		}
		return 0
	}
	totals, err := store.ClaudeUsage(ctx, cfg.Home, since)
	if err != nil {
		return 1
	}
	r.print("\n%s", r.dim(r.t("查询时间", "Queried at")+": "+r.weekday(r.now)+" "+dt(r.now)))
	r.claude(totals, since, *days, *detail, q.Providers["claude"])
	r.credits(q.APICredits.Providers)
	r.codex(q.Providers["codex"])
	for _, name := range []string{"deepseek", "venice", "runninghub", "cloudflare", "google", "gemini"} {
		if p := q.Providers[name]; p != nil && (name != "gemini" || p["error"] != "collector unavailable") {
			r.extra(name, p)
		}
	}
	r.sep()
	r.print("")
	return 0
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	info, e := os.Stdout.Stat()
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, e == nil && info.Mode()&os.ModeCharDevice != 0)
	stop()
	os.Exit(code)
}
