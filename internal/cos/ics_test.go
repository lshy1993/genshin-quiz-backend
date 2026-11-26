package cos

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestBuildICS(t *testing.T) {
	updated := time.Date(2025, 10, 1, 3, 4, 5, 0, time.UTC)
	events := []Event{
		{
			DedupKey: strings.Repeat("a", 64), Title: "コスプレ博; 春, 夏", StartDate: "2025-12-29", EndDate: "2025-12-31",
			IsAllDay: true, Prefecture: "千葉県", Venue: "幕張メッセ", SourceURL: "https://example.com/e/1",
			UpdatedAt: updated,
		},
		{
			DedupKey: strings.Repeat("b", 64), Title: "撮影会", StartDate: "2025-10-24", EndDate: "2025-10-24",
			StartTime: "10:00", EndTime: "17:30", Region: "関東", UpdatedAt: updated,
		},
	}
	out, err := BuildICS(events, "Cosplay", "cos.moelink.site")
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"BEGIN:VCALENDAR\r\n", "VERSION:2.0\r\n", "BEGIN:VTIMEZONE\r\n", "TZID:Asia/Tokyo\r\n",
		"UID:" + strings.Repeat("a", 32) + "@cos.moelink.site\r\n",
		"DTSTAMP:20251001T030405Z\r\n",
		"DTSTART;VALUE=DATE:20251229\r\n",
		"DTEND;VALUE=DATE:20260101\r\n", // 全天事件结束日 +1，并跨年
		`SUMMARY:コスプレ博\; 春\, 夏`,
		"LOCATION:幕張メッセ（千葉県）",
		"URL:https://example.com/e/1\r\n",
		"DTSTART;TZID=Asia/Tokyo:20251024T100000\r\n",
		"DTEND;TZID=Asia/Tokyo:20251024T173000\r\n",
		"END:VCALENDAR\r\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n%s", want, out)
		}
	}
	if strings.Count(out, "BEGIN:VEVENT") != 2 || strings.Count(out, "END:VEVENT") != 2 {
		t.Error("expected two VEVENT blocks")
	}
}

func TestFoldLineKeepsRunesIntactAndWithinLimit(t *testing.T) {
	line := "SUMMARY:" + strings.Repeat("あ", 60)
	folded := foldLine(line)
	var rebuilt strings.Builder
	for i, part := range strings.Split(strings.TrimSuffix(folded, "\r\n"), "\r\n") {
		if len(part) > 75 {
			t.Errorf("physical line %d is %d octets", i, len(part))
		}
		if !utf8.ValidString(part) {
			t.Errorf("line %d split inside a rune", i)
		}
		rebuilt.WriteString(strings.TrimPrefix(part, " "))
	}
	if rebuilt.String() != line {
		t.Error("unfolding does not restore the original line")
	}
}

func TestResolveRange(t *testing.T) {
	wed := time.Date(2025, 10, 22, 9, 0, 0, 0, jst)
	if from, to, _ := resolveRange("weekend", wed); from != "2025-10-25" || to != "2025-10-26" {
		t.Errorf("weekend from Wednesday = %s..%s", from, to)
	}
	sun := time.Date(2025, 10, 26, 9, 0, 0, 0, jst)
	if from, to, _ := resolveRange("weekend", sun); from != "2025-10-26" || to != "2025-10-26" {
		t.Errorf("weekend on Sunday = %s..%s", from, to)
	}
	if from, to, _ := resolveRange("month", wed); from != "2025-10-01" || to != "2025-10-31" {
		t.Errorf("month = %s..%s", from, to)
	}
	if _, _, ok := resolveRange("someday", wed); ok {
		t.Error("unknown range must be rejected")
	}
}
