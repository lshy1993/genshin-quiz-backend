package cos

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Schedule 是从文本中解析出的一条独立日程（日期均为 Asia/Tokyo 的日历日，存为 UTC 零点）。
// StartMin / EndMin 为当天 0 点起的分钟数，-1 表示页面未给出具体时间。
type Schedule struct {
	Start    time.Time
	End      time.Time
	StartMin int
	EndMin   int
}

func (s Schedule) AllDay() bool { return s.StartMin < 0 }

type tokenKind int

const (
	tokDate tokenKind = iota
	tokTime
	tokRange
)

type dateToken struct {
	kind  tokenKind
	year  int // 0 = 未写
	month int // 0 = 未写
	day   int
	min   int // 仅 tokTime
}

var (
	reWeekday = regexp.MustCompile(`[（(][月火水木金土日祝・,、/\s]+[）)]|[月火水木金土日]曜日?`)
	// 顺序即优先级：完整日期 > 月日 > 斜杠月日 > 仅日 > 时间。
	reToken = regexp.MustCompile(
		`(\d{4})\s*[年/.\-]\s*(\d{1,2})\s*[月/.\-]\s*(\d{1,2})\s*日?` +
			`|(\d{1,2})\s*月\s*(\d{1,2})\s*日?` +
			`|(\d{1,2})/(\d{1,2})` +
			`|(\d{1,2})\s*日` +
			`|(\d{1,2}):(\d{2})` +
			`|(\d{1,2})\s*時(?:\s*(\d{1,2})\s*分?)?` +
			`|[~〜～\-–—−―][^\d~〜～\-–—−―]{0,4}`,
	)
	fullWidth = strings.NewReplacer(
		"０", "0", "１", "1", "２", "2", "３", "3", "４", "4",
		"５", "5", "６", "6", "７", "7", "８", "8", "９", "9",
		"：", ":", "／", "/", "．", ".", "－", "-", "　", " ",
	)
)

func tokenize(text string) []dateToken {
	text = fullWidth.Replace(text)
	text = reWeekday.ReplaceAllString(text, "")

	var toks []dateToken
	for _, loc := range reToken.FindAllStringSubmatchIndex(text, -1) {
		group := func(n int) (int, bool) {
			if loc[2*n] < 0 {
				return 0, false
			}
			v, _ := strconv.Atoi(text[loc[2*n]:loc[2*n+1]])
			return v, true
		}
		matched := text[loc[0]:loc[1]]
		next := ""
		if loc[1] < len(text) {
			next = string([]rune(text[loc[1]:])[0])
		}

		switch {
		case loc[2] >= 0: // yyyy-mm-dd
			y, _ := group(1)
			m, _ := group(2)
			d, _ := group(3)
			if validMD(m, d) {
				toks = append(toks, dateToken{kind: tokDate, year: y, month: m, day: d})
			}
		case loc[8] >= 0: // m月d日
			m, _ := group(4)
			d, _ := group(5)
			if validMD(m, d) {
				toks = append(toks, dateToken{kind: tokDate, month: m, day: d})
			}
		case loc[12] >= 0: // m/d
			m, _ := group(6)
			d, _ := group(7)
			if validMD(m, d) {
				toks = append(toks, dateToken{kind: tokDate, month: m, day: d})
			}
		case loc[16] >= 0: // d日；排除「3日間」「第3日曜」「3日目」
			d, _ := group(8)
			if d >= 1 && d <= 31 && next != "間" && next != "曜" && next != "目" {
				toks = append(toks, dateToken{kind: tokDate, day: d})
			}
		case loc[18] >= 0: // hh:mm
			h, _ := group(9)
			mi, _ := group(10)
			if h <= 24 && mi <= 59 {
				toks = append(toks, dateToken{kind: tokTime, min: h*60 + mi})
			}
		case loc[22] >= 0: // h時m分
			h, _ := group(11)
			mi, _ := group(12)
			if h <= 24 && mi <= 59 {
				toks = append(toks, dateToken{kind: tokTime, min: h*60 + mi})
			}
		default:
			if strings.TrimSpace(matched) != "" {
				toks = append(toks, dateToken{kind: tokRange})
			}
		}
	}
	return toks
}

func validMD(m, d int) bool { return m >= 1 && m <= 12 && d >= 1 && d <= 31 }

func civil(y, m, d int) (time.Time, bool) {
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	if t.Year() != y || int(t.Month()) != m || t.Day() != d {
		return time.Time{}, false
	}
	return t, true
}

// inferYear 为只写了月日的日期选择最接近抓取时间的年份，处理年底抓取次年 1~3 月活动等跨年场景。
func inferYear(m, d int, now time.Time) (time.Time, bool) {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	var best time.Time
	var bestDiff time.Duration
	found := false
	for _, y := range []int{now.Year() - 1, now.Year(), now.Year() + 1} {
		cand, ok := civil(y, m, d)
		if !ok {
			continue
		}
		diff := cand.Sub(today)
		if diff < 0 {
			diff = -diff
		}
		if !found || diff < bestDiff {
			best, bestDiff, found = cand, diff, true
		}
	}
	return best, found
}

const maxSpanDays = 366

// ParseSchedules 从一段日期文本中提取日程：
//   - 「10月24日」「2025/10/24」等单日
//   - 「12月29日~31日」「12月29日~1月3日」等连续多日（自动处理跨年）
//   - 「11月1日・8日・15日」等离散日期，拆分为多条
//   - 「10:00~17:00」「10時〜17時」等时间段；没有时间的视为全天
//
// now 为抓取时间，用于推断缺省年份。
func ParseSchedules(text string, now time.Time) []Schedule {
	now = now.In(jst)
	toks := tokenize(text)

	var items []*Schedule
	var pending []*Schedule
	type timeRun struct{ start, end int }
	var pre *timeRun

	var ctxYear, ctxMonth int

	resolveStart := func(t dateToken) (time.Time, bool) {
		if t.year > 0 {
			return civil(t.year, t.month, t.day)
		}
		if t.month == 0 {
			if ctxMonth == 0 {
				return time.Time{}, false
			}
			return civil(ctxYear, ctxMonth, t.day)
		}
		return inferYear(t.month, t.day, now)
	}

	n := len(toks)
	for i := 0; i < n; {
		tok := toks[i]
		switch tok.kind {
		case tokDate:
			start, ok := resolveStart(tok)
			i++
			if !ok {
				continue
			}
			ctxYear, ctxMonth = start.Year(), int(start.Month())
			it := &Schedule{Start: start, End: start, StartMin: -1, EndMin: -1}
			hasTime := false
			if i < n && toks[i].kind == tokTime {
				it.StartMin, hasTime = toks[i].min, true
				i++
			}
			if i < n && toks[i].kind == tokRange {
				k := i + 1
				switch {
				case k < n && toks[k].kind == tokDate:
					if end, ok := resolveEnd(toks[k], start); ok {
						it.End = end
					}
					k++
					if k < n && toks[k].kind == tokTime && hasTime {
						it.EndMin = toks[k].min
						k++
					}
				case k < n && toks[k].kind == tokTime:
					if hasTime {
						it.EndMin = toks[k].min
					}
					k++
				}
				i = k
			}
			if it.End.Sub(it.Start) > maxSpanDays*24*time.Hour {
				continue
			}
			items = append(items, it)
			if !hasTime {
				pending = append(pending, it)
				continue
			}
			// 「11月1日・8日 10:00-16:00」：时间写在最后一个日期后，对前面还没有时间的日期同样适用
			for _, p := range pending {
				p.StartMin, p.EndMin = it.StartMin, it.EndMin
			}
			pending = nil
		case tokTime:
			run := timeRun{start: tok.min, end: -1}
			i++
			if i < n && toks[i].kind == tokRange {
				i++
				if i < n && toks[i].kind == tokTime {
					run.end = toks[i].min
					i++
				}
			} else if i < n && toks[i].kind == tokTime && toks[i].min > run.start {
				run.end = toks[i].min
				i++
			}
			if len(pending) == 0 {
				pre = &run
				continue
			}
			for _, it := range pending {
				it.StartMin, it.EndMin = run.start, run.end
			}
			pending = nil
		default:
			i++
		}
	}

	if pre != nil {
		for _, it := range items {
			if it.StartMin < 0 {
				it.StartMin, it.EndMin = pre.start, pre.end
			}
		}
	}

	seen := map[Schedule]bool{}
	var out []Schedule
	for _, it := range items {
		if it.EndMin >= 0 && it.StartMin < 0 {
			it.EndMin = -1
		}
		if seen[*it] {
			continue
		}
		seen[*it] = true
		out = append(out, *it)
	}
	return out
}

// resolveEnd 解析连续日期的结束日；结束日早于开始日时视为跨年（如 12月29日~1月3日）。
func resolveEnd(t dateToken, start time.Time) (time.Time, bool) {
	year, month := t.year, t.month
	if year == 0 {
		year = start.Year()
	}
	if month == 0 {
		month = int(start.Month())
	}
	end, ok := civil(year, month, t.day)
	if !ok {
		return time.Time{}, false
	}
	if end.Before(start) && t.year == 0 && t.month != 0 {
		end, ok = civil(year+1, month, t.day)
	}
	if !ok || end.Before(start) {
		return start, false
	}
	return end, true
}
