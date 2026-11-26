package cos

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
)

func TestDetectAndResolveLocation(t *testing.T) {
	if p, ok := DetectPrefecture("会場：幕张展览馆（千叶县）", false); !ok || p.JA != "千葉県" {
		t.Errorf("simplified Chinese name: got %+v %v", p, ok)
	}
	// 「東京都」不能被误判成「京都」
	if p, ok := DetectPrefecture("東京都江東区", true); !ok || p.JA != "東京都" {
		t.Errorf("got %+v %v, want 東京都", p, ok)
	}
	if _, ok := DetectPrefecture("東京ビッグサイト", false); ok {
		t.Error("stem must not match when allowStem is false")
	}
	if p, ok := DetectPrefecture("東京ビッグサイト", true); !ok || p.JA != "東京都" {
		t.Errorf("stem match: got %+v %v", p, ok)
	}

	region, pref, ok := ResolveLocation("关东")
	if !ok || region != "関東" || pref != "" {
		t.Errorf("ResolveLocation(关东) = %q %q %v", region, pref, ok)
	}
	region, pref, ok = ResolveLocation("千叶县")
	if !ok || region != "関東" || pref != "千葉県" {
		t.Errorf("ResolveLocation(千叶县) = %q %q %v", region, pref, ok)
	}

	region, pref, ok = ResolveSlug("kanto")
	if !ok || region != "関東" || pref != "" {
		t.Errorf("ResolveSlug(kanto) = %q %q %v", region, pref, ok)
	}
	if _, pref, ok = ResolveSlug("chiba"); !ok || pref != "千葉県" {
		t.Errorf("ResolveSlug(chiba) pref = %q %v", pref, ok)
	}
	if _, _, ok = ResolveSlug("atlantis"); ok {
		t.Error("unknown slug must not resolve")
	}

	var kanto int
	for _, r := range Regions() {
		if r.Slug == "kanto" {
			kanto = len(r.Prefectures)
		}
	}
	if kanto != 7 {
		t.Errorf("kanto has %d prefectures, want 7", kanto)
	}
	if len(prefectureList) != 47 {
		t.Errorf("got %d prefectures, want 47", len(prefectureList))
	}
}

func TestDedupKeyIgnoresWidthCaseAndPunctuation(t *testing.T) {
	a := DedupKey("コスプレ  Festa！", "2025-10-24", "東京ビッグサイト")
	b := DedupKey("コスプレ FESTA", "2025-10-24", "東京ビッグサイト")
	if a != b {
		t.Error("expected equal keys for visually identical titles")
	}
	if a == DedupKey("コスプレ FESTA", "2025-10-25", "東京ビッグサイト") {
		t.Error("different start date must change the key")
	}
	if len(a) != 64 {
		t.Errorf("key length = %d, want 64", len(a))
	}
}

const listHTML = `<html><body>
<ul>
  <li class="menu-item"><a href="/about">About</a></li>
</ul>
<ul class="events">
  <li><a href="/e/1"><h3>コスプレ博 in 幕張</h3></a><p class="date">11月1日・8日 10:00〜17:00</p><p class="place">幕張メッセ（千葉県）</p></li>
  <li><a href="https://example.com/e/2"><h3>冬の大撮影会</h3></a><p class="date">12月29日〜1月3日</p><p class="place">東京ビッグサイト</p></li>
  <li><a href="javascript:alert(1)"><h3>日付なしイベント</h3></a></li>
  <li><a href="javascript:alert(1)"><h3>怪しいリンク</h3></a><p class="date">10月30日</p></li>
</ul></body></html>`

func parseFixture(t *testing.T, cfg ParserConfig) ([]ParsedEvent, int) {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(listHTML))
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("https://source.example/list")
	src := Source{ID: 1, URL: "https://source.example/list", DefaultRegion: "関東"}
	return ParseEvents(doc, base, src, cfg, time.Date(2025, 10, 1, 0, 0, 0, 0, jst))
}

func TestParseEventsHeuristic(t *testing.T) {
	events, _ := parseFixture(t, ParserConfig{})
	if len(events) != 4 {
		t.Fatalf("got %d events, want 4 (2 discrete days + multi-day + 1 with unsafe link): %+v", len(events), events)
	}
	first := events[0]
	if first.Title != "コスプレ博 in 幕張" || first.Prefecture != "千葉県" || first.Region != "関東" {
		t.Errorf("unexpected first event: %+v", first)
	}
	if first.SourceURL != "https://source.example/e/1" {
		t.Errorf("relative link not resolved: %q", first.SourceURL)
	}
	if first.Schedule.StartMin != 600 || first.Schedule.EndMin != 1020 {
		t.Errorf("time range not parsed: %+v", first.Schedule)
	}
	winter := events[2]
	if winter.Prefecture != "東京都" || !winter.Schedule.End.Equal(d(2026, 1, 3)) {
		t.Errorf("unexpected winter event: %+v", winter)
	}
	if events[3].SourceURL != "https://source.example/list" {
		t.Errorf("javascript: link must fall back to the source URL, got %q", events[3].SourceURL)
	}
}

func TestParseEventsSelectors(t *testing.T) {
	cfg, err := resolveParserConfig("default", []byte(`{
		"item_selector": "ul.events > li",
		"title": "h3",
		"date": {"selector": ".date", "regex": "(\\d+月\\d+日)"},
		"venue": ".place"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	events, skipped := parseFixture(t, cfg)
	if skipped != 1 {
		t.Errorf("skipped = %d, want 1 (the item without a date)", skipped)
	}
	// regex 只取第一个「m月d日」，所以不再展开离散日期
	if len(events) != 3 {
		t.Fatalf("got %d events, want 3: %+v", len(events), events)
	}
	if events[0].Venue != "幕張メッセ（千葉県）" {
		t.Errorf("venue = %q", events[0].Venue)
	}
}

func TestValidateParserConfig(t *testing.T) {
	if err := ValidateParserConfig("default", []byte(`{"item_selector": "li[["}`)); err == nil {
		t.Error("invalid selector must be rejected")
	}
	if err := ValidateParserConfig("default", []byte(`{"date": {"regex": "("}}`)); err == nil {
		t.Error("invalid regex must be rejected")
	}
	if err := ValidateParserConfig("nope", nil); err == nil {
		t.Error("unknown parser_type must be rejected")
	}
	if err := ValidateParserConfig("default", []byte(`{}`)); err != nil {
		t.Errorf("empty config must be valid: %v", err)
	}
}
