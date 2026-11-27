package cos

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
)

func parseSiteFixture(t *testing.T, parserType string, raw string, now time.Time) []ParsedEvent {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := resolveParserConfig(parserType, nil)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("https://source.example/list")
	src := Source{ID: 1, URL: "https://source.example/list", ParserType: parserType}
	events, _ := ParseEvents(doc, base, src, cfg, now)
	return events
}

func TestParseCossanCards(t *testing.T) {
	const raw = `<html><body>
<a href="/news/" class="news-ticker">
  <span class="news-ticker-date">2026.10.22 18:26</span>
  <span>12月12日(土)「COSSAN at テスト」開催決定！</span>
</a>
<a href="/events/test-20261212-13/" class="event-banner">
  <p class="event-banner-title">COSSAN at テスト　2026年12/12(土)</p>
  <div class="event-banner-meta"><span>2026年12月12日 11:00</span></div>
</a>
<a href="/tokyo-cosplay-collection/" class="event-banner">
  <p class="event-banner-title">TokyoCosplayCollection in COSSAN</p>
</a>
</body></html>`

	now := time.Date(2026, 11, 27, 0, 0, 0, 0, jst)
	events := parseSiteFixture(t, "cossan", raw, now)
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1: %+v", len(events), events)
	}
	e := events[0]
	if e.Title != "COSSAN at テスト 2026年12/12(土)" {
		t.Errorf("title = %q", e.Title)
	}
	if got := e.Schedule.Start.Format("2006-01-02"); got != "2026-12-12" {
		t.Errorf("start = %s", got)
	}
	if e.Schedule.StartMin != 11*60 {
		t.Errorf("start minutes = %d, want 660", e.Schedule.StartMin)
	}
	if e.Schedule.End.Format("2006-01-02") != "2026-12-13" {
		t.Errorf("end date = %s, want URL range end", e.Schedule.End)
	}
	if e.SourceURL != "https://source.example/events/test-20261212-13/" {
		t.Errorf("link = %q", e.SourceURL)
	}
}

func TestParseCocofuriCalendar(t *testing.T) {
	const raw = `<html><body>
<div id="schedule">
  <nav class="b-tab_navigation"><ul>
    <li><span>１１月</span></li>
    <li><span>１２月</span></li>
    <li><span>０１月</span></li>
    <li><span>０２月</span></li>
  </ul></nav>
  <div class="b-tab_contents">
    <div class="column"><p class="c-enclosure">
      <span>２８日（土）<a href="https://cocofuri.net/event/hodogaya/20261128/index.html">保土ケ谷公園</a></span><br>
      <span>３０日（土）<a href="#" class="js-link_scroller">ガスミュージアム</a></span>
      <span><a href="https://cocofuri.net/basic13/raumen/index.html#gallery">新横浜ラーメン博物館</a></span>
    </p></div>
    <div class="column"><p class="c-enclosure">
      <span>２６日（土）<a href="https://cocofuri.net/event/chinatown/20261226-27/index.html">横浜中華街-春節燈花-</a></span><br>
      <span>２７日（日）<a href="https://cocofuri.net/event/chinatown/20261226-27/index.html">横浜中華街-春節燈花-🫖</a></span>
    </p></div>
    <div class="column"><p class="c-enclosure">
      <span>１６日（土）<a href="https://cocofuri.net/event/chinatown/20270116-17/index.html">横浜中華街-春節燈花-</a></span>
    </p></div>
    <div class="column"><p class="c-enclosure"></p></div>
  </div>
</div>
</body></html>`

	now := time.Date(2026, 11, 27, 0, 0, 0, 0, jst)
	events := parseSiteFixture(t, "cocofuri", raw, now)
	if len(events) != 4 {
		t.Fatalf("got %d events, want 4: %+v", len(events), events)
	}

	byStart := map[string]ParsedEvent{}
	for _, e := range events {
		byStart[e.Schedule.Start.Format("2006-01-02")] = e
	}

	hodogaya, ok := byStart["2026-11-28"]
	if !ok {
		t.Fatal("missing 保土ケ谷公園")
	}
	if hodogaya.Schedule.End != hodogaya.Schedule.Start {
		t.Errorf("hodogaya schedule = %+v", hodogaya.Schedule)
	}
	if hodogaya.Title != "ココフリ at 保土ケ谷公園" {
		t.Errorf("hodogaya title = %q", hodogaya.Title)
	}

	rangeEvent, ok := byStart["2026-12-26"]
	if !ok {
		t.Fatal("missing 12/26 range event")
	}
	if rangeEvent.Schedule.End.Format("2006-01-02") != "2026-12-27" {
		t.Errorf("range schedule = %+v", rangeEvent.Schedule)
	}

	// href="#" 的条目没有详情页，日期取列月份（11 月 30 日）。
	gasmuseum, ok := byStart["2026-11-30"]
	if !ok {
		t.Fatal("missing ガスミュージアム")
	}
	if gasmuseum.Venue != "ガスミュージアム" {
		t.Errorf("gasmuseum venue = %q", gasmuseum.Venue)
	}
	if gasmuseum.SourceURL != "https://source.example/list" {
		t.Errorf("gasmuseum link = %q", gasmuseum.SourceURL)
	}

	// 没有日期的画廊链接不应生成活动。
	for _, e := range events {
		if e.Venue == "新横浜ラーメン博物館" {
			t.Error("gallery-only line must not produce an event")
		}
	}

	// 2027-01-16~17 的跨日链接。
	janRange, ok := byStart["2027-01-16"]
	if !ok {
		t.Fatal("missing 2027-01-16 range event")
	}
	if janRange.Schedule.End.Format("2006-01-02") != "2027-01-17" {
		t.Errorf("january range end = %s", janRange.Schedule.End)
	}
}
