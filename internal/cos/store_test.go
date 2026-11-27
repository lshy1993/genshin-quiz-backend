package cos

import (
	"testing"
)

func TestAdminEventFilterAlwaysHasWhereClause(t *testing.T) {
	where, args := EventFilter{AllStatuses: true}.where()
	if where == "" || len(args) != 0 {
		t.Fatalf("empty admin filter must still yield a WHERE clause: %q %v", where, args)
	}
}

func TestValidateEvent(t *testing.T) {
	valid := Event{
		Title: "テスト", StartDate: "2026-12-12", EndDate: "2026-12-13",
		IsAllDay: true, StartTime: "10:00", EndTime: "16:00", Status: StatusPublished,
	}
	if err := validateEvent(&valid); err != nil {
		t.Fatalf("valid event rejected: %v", err)
	}
	if valid.StartTime != "" || valid.EndTime != "" {
		t.Errorf("all-day event must clear times, got %q %q", valid.StartTime, valid.EndTime)
	}

	bad := valid
	bad.EndDate = "2026-12-11"
	if err := validateEvent(&bad); err == nil {
		t.Error("end date before start must fail")
	}

	bad = valid
	bad.Status = "unknown"
	if err := validateEvent(&bad); err == nil {
		t.Error("unknown status must fail")
	}

	bad = valid
	bad.Title = ""
	if err := validateEvent(&bad); err == nil {
		t.Error("empty title must fail")
	}
}

func TestNormalizeRegionText(t *testing.T) {
	cases := map[string]string{"关东": "関東", "神奈川県": "神奈川県", "": ""}
	for in, want := range cases {
		if got := normalizeRegionText(in); got != want {
			t.Errorf("normalizeRegionText(%q) = %q, want %q", in, got, want)
		}
	}
}
