package cos

import (
	"testing"
	"time"
)

func d(y, m, day int) time.Time { return time.Date(y, time.Month(m), day, 0, 0, 0, 0, time.UTC) }

func TestParseSchedules(t *testing.T) {
	now := time.Date(2025, 10, 1, 12, 0, 0, 0, jst)

	tests := []struct {
		name string
		text string
		now  time.Time
		want []Schedule
	}{
		{"single day", "10月24日(土)", now,
			[]Schedule{{d(2025, 10, 24), d(2025, 10, 24), -1, -1}}},
		{"explicit year with slashes", "2026/3/5", now,
			[]Schedule{{d(2026, 3, 5), d(2026, 3, 5), -1, -1}}},
		{"full-width digits", "２０２５年１１月３日", now,
			[]Schedule{{d(2025, 11, 3), d(2025, 11, 3), -1, -1}}},
		{"multi-day same month", "12月29~31日", now,
			[]Schedule{{d(2025, 12, 29), d(2025, 12, 31), -1, -1}}},
		{"multi-day with weekdays", "10月24日(金)〜10月26日(日)", now,
			[]Schedule{{d(2025, 10, 24), d(2025, 10, 26), -1, -1}}},
		{"range across year end", "12月29日〜1月3日", now,
			[]Schedule{{d(2025, 12, 29), d(2026, 1, 3), -1, -1}}},
		{"discrete dates split", "11月1日・8日・15日", now,
			[]Schedule{
				{d(2025, 11, 1), d(2025, 11, 1), -1, -1},
				{d(2025, 11, 8), d(2025, 11, 8), -1, -1},
				{d(2025, 11, 15), d(2025, 11, 15), -1, -1},
			}},
		{"time range", "10月24日 10:00〜17:30", now,
			[]Schedule{{d(2025, 10, 24), d(2025, 10, 24), 600, 1050}}},
		{"kanji time", "10月24日 10時～17時", now,
			[]Schedule{{d(2025, 10, 24), d(2025, 10, 24), 600, 1020}}},
		{"time applies to all discrete dates", "11月1日・8日 10:00-16:00", now,
			[]Schedule{
				{d(2025, 11, 1), d(2025, 11, 1), 600, 960},
				{d(2025, 11, 8), d(2025, 11, 8), 600, 960},
			}},
		{"per-day times", "10/24 10:00~17:00 / 10/25 10:00~16:00", now,
			[]Schedule{
				{d(2025, 10, 24), d(2025, 10, 24), 600, 1020},
				{d(2025, 10, 25), d(2025, 10, 25), 600, 960},
			}},
		{"overnight", "10/24 22:00 ~ 10/25 04:00", now,
			[]Schedule{{d(2025, 10, 24), d(2025, 10, 25), 1320, 240}}},
		{"december crawl sees next January", "1月10日", time.Date(2025, 12, 20, 0, 0, 0, 0, jst),
			[]Schedule{{d(2026, 1, 10), d(2026, 1, 10), -1, -1}}},
		{"january crawl keeps last December", "12月28日", time.Date(2026, 1, 5, 0, 0, 0, 0, jst),
			[]Schedule{{d(2025, 12, 28), d(2025, 12, 28), -1, -1}}},
		{"duration and nth weekday are not dates", "3日間開催 第2土曜日", now, nil},
		{"invalid date ignored", "2月30日", now, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseSchedules(tt.text, tt.now)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d schedules %+v, want %d %+v", len(got), got, len(tt.want), tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("schedule %d = %+v, want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}
}
