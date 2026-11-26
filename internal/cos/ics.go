package cos

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 日本不实行夏令时，VTIMEZONE 只需一个固定偏移的 STANDARD 组件。
const vtimezoneTokyo = "BEGIN:VTIMEZONE\r\n" +
	"TZID:Asia/Tokyo\r\n" +
	"BEGIN:STANDARD\r\n" +
	"DTSTART:19700101T000000\r\n" +
	"TZOFFSETFROM:+0900\r\n" +
	"TZOFFSETTO:+0900\r\n" +
	"TZNAME:JST\r\n" +
	"END:STANDARD\r\n" +
	"END:VTIMEZONE\r\n"

func escapeICSText(s string) string {
	return strings.NewReplacer(
		`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`,
	).Replace(s)
}

// foldLine 按 RFC 5545 §3.1 在 75 个八位字节处折行，且不拆开 UTF-8 字符。
func foldLine(line string) string {
	const limit = 75
	if len(line) <= limit {
		return line + "\r\n"
	}
	var b strings.Builder
	size := 0
	for _, r := range line {
		w := utf8.RuneLen(r)
		if size+w > limit {
			b.WriteString("\r\n ")
			size = 1 // 续行开头的空格
		}
		b.WriteRune(r)
		size += w
	}
	b.WriteString("\r\n")
	return b.String()
}

func parseLocalDate(s string) (time.Time, error) {
	return time.Parse("2006-01-02", s)
}

// localStamp 返回 floating 本地时间格式；hhmm 允许 24:00。
func localStamp(date, hhmm string) (string, error) {
	d, err := parseLocalDate(date)
	if err != nil {
		return "", err
	}
	if hhmm != "" {
		h, errH := strconv.Atoi(hhmm[:2])
		m, errM := strconv.Atoi(hhmm[3:])
		if errH != nil || errM != nil {
			return "", fmt.Errorf("invalid time %q", hhmm)
		}
		d = d.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
	}
	return d.Format("20060102T150405"), nil
}

func location(e Event) string {
	switch {
	case e.Venue != "" && e.Prefecture != "" && !strings.Contains(e.Venue, e.Prefecture):
		return e.Venue + "（" + e.Prefecture + "）"
	case e.Venue != "":
		return e.Venue
	default:
		return e.Prefecture
	}
}

// BuildICS 生成标准 iCalendar 文本。UID 取自 dedup_key，使同一活动在多次同步中保持同一个 UID。
func BuildICS(events []Event, calName, uidDomain string) (string, error) {
	var b strings.Builder
	line := func(s string) { b.WriteString(foldLine(s)) }

	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//MoeLink//Cos Event Calendar//JA")
	line("CALSCALE:GREGORIAN")
	line("METHOD:PUBLISH")
	line("X-WR-CALNAME:" + escapeICSText(calName))
	line("X-WR-TIMEZONE:Asia/Tokyo")
	line("REFRESH-INTERVAL;VALUE=DURATION:PT6H")
	line("X-PUBLISHED-TTL:PT6H")
	b.WriteString(vtimezoneTokyo)

	for _, e := range events {
		uid := e.DedupKey
		if len(uid) > 32 {
			uid = uid[:32]
		}

		line("BEGIN:VEVENT")
		line("UID:" + uid + "@" + uidDomain)
		line("DTSTAMP:" + e.UpdatedAt.UTC().Format("20060102T150405Z"))

		if e.IsAllDay || e.StartTime == "" {
			start, err := parseLocalDate(e.StartDate)
			if err != nil {
				return "", err
			}
			end, err := parseLocalDate(e.EndDate)
			if err != nil {
				return "", err
			}
			// 全天事件的 DTEND 为不含的结束日，需 +1 天。
			line("DTSTART;VALUE=DATE:" + start.Format("20060102"))
			line("DTEND;VALUE=DATE:" + end.AddDate(0, 0, 1).Format("20060102"))
		} else {
			startStamp, err := localStamp(e.StartDate, e.StartTime)
			if err != nil {
				return "", err
			}
			line("DTSTART;TZID=Asia/Tokyo:" + startStamp)
			endStamp := ""
			switch {
			case e.EndTime != "":
				endStamp, err = localStamp(e.EndDate, e.EndTime)
			case e.EndDate != e.StartDate:
				// 多日活动只给了开始时间：覆盖到结束日当天结束。
				end, perr := parseLocalDate(e.EndDate)
				if perr != nil {
					return "", perr
				}
				endStamp = end.AddDate(0, 0, 1).Format("20060102T150405")
			}
			if err != nil {
				return "", err
			}
			if endStamp != "" {
				line("DTEND;TZID=Asia/Tokyo:" + endStamp)
			}
		}

		line("SUMMARY:" + escapeICSText(e.Title))
		if loc := location(e); loc != "" {
			line("LOCATION:" + escapeICSText(loc))
		}
		var desc []string
		if e.Region != "" || e.Prefecture != "" {
			desc = append(desc, strings.TrimSpace(e.Region+" "+e.Prefecture))
		}
		if e.SourceURL != "" {
			desc = append(desc, e.SourceURL)
			line("URL:" + e.SourceURL)
		}
		if len(desc) > 0 {
			line("DESCRIPTION:" + escapeICSText(strings.Join(desc, "\n")))
		}
		line("END:VEVENT")
	}
	line("END:VCALENDAR")
	return b.String(), nil
}
