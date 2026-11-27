package cos

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/andybalholm/cascadia"
	"golang.org/x/net/html"
)

// FieldSpec 描述如何从条目元素中取出一个字段。
// 在 JSON 中既可以写成字符串（仅 CSS 选择器，取文本），也可以写成对象：
// {"selector": "a", "attr": "href", "regex": "(\\d+月\\d+日)"}。
type FieldSpec struct {
	Selector string `json:"selector"`
	Attr     string `json:"attr"`
	Regex    string `json:"regex"` // 有捕获组时取第 1 组，否则取整个匹配
}

func (f FieldSpec) IsZero() bool { return f == FieldSpec{} }

func (f *FieldSpec) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		*f = FieldSpec{Selector: s}
		return nil
	}
	type plain FieldSpec
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*f = FieldSpec(p)
	return nil
}

// ParserConfig 是 crawl_sources.parser_config 的结构。
// item_selector 为空时使用启发式解析：自动寻找「含日期且含标题」的最内层列表条目。
type ParserConfig struct {
	ItemSelector string    `json:"item_selector"`
	Title        FieldSpec `json:"title"`
	Date         FieldSpec `json:"date"`
	Venue        FieldSpec `json:"venue"`
	Prefecture   FieldSpec `json:"prefecture"`
	Link         FieldSpec `json:"link"`
}

// parserPresets 为 parser_type 提供默认配置；parser_config 中的字段会覆盖预设。
// 目前只有 default（启发式）。针对具体站点调好选择器后，可在此登记同名预设。
var parserPresets = map[string]ParserConfig{
	"default": {},
	// COSSAN：首页活动卡片本身就是一个 <a class="event-banner">，
	// 标题 / 日期都在卡片内，直接按选择器取即可。
	"cossan": {
		// 只取带日期行的活动卡，排除首页上无日期的 TCC 宣传 banner。
		ItemSelector: "a.event-banner:has(.event-banner-meta span)",
		Title:        FieldSpec{Selector: ".event-banner-title"},
		Date:         FieldSpec{Selector: ".event-banner-meta"},
		Link:         FieldSpec{Attr: "href"},
	},
	// COCOFURI：日期只写在表头的月份里（列内只有「２８日」），
	// 但每个活动链接的 URL 带 yyyymmdd，交给专用解析器按 URL 取日期。
	"cocofuri": {},
}

func ParserTypes() []string {
	out := make([]string, 0, len(parserPresets))
	for name := range parserPresets {
		out = append(out, name)
	}
	return out
}

func resolveParserConfig(parserType string, raw json.RawMessage) (ParserConfig, error) {
	cfg, ok := parserPresets[parserType]
	if !ok {
		return cfg, fmt.Errorf("unknown parser_type %q", parserType)
	}
	if len(raw) > 0 && string(raw) != "null" {
		var override ParserConfig
		if err := json.Unmarshal(raw, &override); err != nil {
			return cfg, fmt.Errorf("invalid parser_config: %w", err)
		}
		cfg = mergeConfig(cfg, override)
	}
	return cfg, validateConfig(cfg)
}

func mergeConfig(base, o ParserConfig) ParserConfig {
	if o.ItemSelector != "" {
		base.ItemSelector = o.ItemSelector
	}
	for _, p := range []struct {
		dst *FieldSpec
		src FieldSpec
	}{
		{&base.Title, o.Title}, {&base.Date, o.Date}, {&base.Venue, o.Venue},
		{&base.Prefecture, o.Prefecture}, {&base.Link, o.Link},
	} {
		if !p.src.IsZero() {
			*p.dst = p.src
		}
	}
	return base
}

// ValidateParserConfig 供 Admin 保存时提前发现错误的选择器 / 正则。
func ValidateParserConfig(parserType string, raw json.RawMessage) error {
	_, err := resolveParserConfig(parserType, raw)
	return err
}

func validateConfig(cfg ParserConfig) error {
	for name, spec := range map[string]FieldSpec{
		"title": cfg.Title, "date": cfg.Date, "venue": cfg.Venue,
		"prefecture": cfg.Prefecture, "link": cfg.Link,
	} {
		if spec.Regex != "" {
			if _, err := regexp.Compile(spec.Regex); err != nil {
				return fmt.Errorf("%s.regex: %w", name, err)
			}
		}
		if err := selectorError(spec.Selector); err != nil {
			return fmt.Errorf("%s.selector: %w", name, err)
		}
	}
	if err := selectorError(cfg.ItemSelector); err != nil {
		return fmt.Errorf("item_selector: %w", err)
	}
	return nil
}

func selectorError(selector string) error {
	if selector == "" {
		return nil
	}
	_, err := cascadia.Compile(selector)
	return err
}

func cleanText(s string) string { return strings.Join(strings.Fields(s), " ") }

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max])
}

func selectIn(item *goquery.Selection, selector string) *goquery.Selection {
	if selector == "" {
		return item
	}
	if found := item.Find(selector); found.Length() > 0 {
		return found
	}
	return item.Filter(selector)
}

// extract 取字段值。joinAll 为真时合并所有匹配元素（用于日期，常被拆在多个节点里）。
func extract(item *goquery.Selection, spec FieldSpec, joinAll bool) string {
	sel := selectIn(item, spec.Selector)
	if sel.Length() == 0 {
		return ""
	}
	if !joinAll {
		sel = sel.First()
	}
	var value string
	switch {
	case spec.Attr != "":
		value = sel.First().AttrOr(spec.Attr, "")
	case joinAll:
		parts := make([]string, 0, sel.Length())
		sel.Each(func(_ int, s *goquery.Selection) { parts = append(parts, s.Text()) })
		value = strings.Join(parts, " ")
	default:
		value = sel.Text()
	}
	value = cleanText(value)
	if spec.Regex != "" {
		re, err := regexp.Compile(spec.Regex)
		if err != nil {
			return ""
		}
		m := re.FindStringSubmatch(value)
		if m == nil {
			return ""
		}
		if len(m) > 1 {
			return cleanText(m[1])
		}
		return cleanText(m[0])
	}
	return value
}

const heuristicItemSelector = "article, li, tr, dl, [class*=event], [class*=card], [class*=item]"

// heuristicItems 返回含有可解析日期的最内层条目，避免父容器把多条活动合并成一条。
func heuristicItems(doc *goquery.Document, now time.Time) []*goquery.Selection {
	var candidates []*goquery.Selection
	hasDescendant := map[*html.Node]bool{}
	doc.Find(heuristicItemSelector).Each(func(_ int, s *goquery.Selection) {
		if len(ParseSchedules(s.Text(), now)) == 0 {
			return
		}
		candidates = append(candidates, s)
		for p := s.Nodes[0].Parent; p != nil; p = p.Parent {
			hasDescendant[p] = true
		}
	})
	var leaves []*goquery.Selection
	for _, c := range candidates {
		if !hasDescendant[c.Nodes[0]] {
			leaves = append(leaves, c)
		}
	}
	return leaves
}

func heuristicTitle(item *goquery.Selection) string {
	for _, selector := range []string{"h1,h2,h3,h4,h5,h6", "[class*=title]", "[class*=name]", "a"} {
		if t := cleanText(item.Find(selector).First().Text()); utf8.RuneCountInString(t) >= 2 {
			return t
		}
	}
	return ""
}

func heuristicVenue(item *goquery.Selection) string {
	return cleanText(item.Find("[class*=place], [class*=venue], [class*=location], [class*=area]").First().Text())
}

func safeLink(raw string, base *url.URL) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := base.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.String()
}

var reURLDateRange = regexp.MustCompile(`(?:^|[-/])(\d{4})(\d{2})(\d{2})-(\d{2})(?:/|$)`)

// extendEndFromURL 处理「卡片只写首日，链接里写了日期范围」的站点，
// 例如 COSSAN 的 /events/...-20261212-13/。只有 URL 首日与解析出的开始日一致时才扩展。
func extendEndFromURL(sc Schedule, link string) Schedule {
	u, err := url.Parse(link)
	if err != nil {
		return sc
	}
	m := reURLDateRange.FindStringSubmatch(u.Path)
	if m == nil {
		return sc
	}
	year, _ := strconv.Atoi(m[1])
	month, _ := strconv.Atoi(m[2])
	day, _ := strconv.Atoi(m[3])
	start, ok := civil(year, month, day)
	if !ok || !start.Equal(sc.Start) {
		return sc
	}
	endDay, _ := strconv.Atoi(m[4])
	if endDay < 1 || endDay > 31 {
		return sc
	}
	end := time.Date(year, time.Month(month), endDay, 0, 0, 0, 0, time.UTC)
	if endDay < day {
		end = time.Date(year, time.Month(month)+1, endDay, 0, 0, 0, 0, time.UTC)
	}
	if end.After(sc.End) {
		sc.End = end
	}
	return sc
}

// ParseEvents 把抓取到的页面解析成活动列表；skipped 为被丢弃（缺标题或日期）的条目数。
func ParseEvents(
	doc *goquery.Document,
	base *url.URL,
	src Source,
	cfg ParserConfig,
	now time.Time,
) (events []ParsedEvent, skipped int) {
	if src.ParserType == "cocofuri" {
		return parseCocofuriEvents(doc, base, src, now)
	}

	var items []*goquery.Selection
	if cfg.ItemSelector != "" {
		doc.Find(cfg.ItemSelector).Each(func(_ int, s *goquery.Selection) { items = append(items, s) })
	} else {
		items = heuristicItems(doc, now)
	}

	defaultRegion, defaultPref, _ := ResolveLocation(src.DefaultRegion)
	seen := map[string]bool{}

	for _, item := range items {
		title := extract(item, cfg.Title, false)
		if cfg.Title.IsZero() {
			title = heuristicTitle(item)
		}
		dateText := item.Text()
		if !cfg.Date.IsZero() {
			dateText = extract(item, cfg.Date, true)
		}
		schedules := ParseSchedules(dateText, now)
		if title == "" || len(schedules) == 0 {
			skipped++
			continue
		}

		venue := extract(item, cfg.Venue, false)
		if cfg.Venue.IsZero() {
			venue = heuristicVenue(item)
		}
		prefText := extract(item, cfg.Prefecture, false)

		region, prefecture := defaultRegion, defaultPref
		if p, ok := DetectPrefecture(prefText, true); ok {
			region, prefecture = p.Region, p.JA
		} else if p, ok := DetectPrefecture(venue, true); ok {
			region, prefecture = p.Region, p.JA
		} else if p, ok := DetectPrefecture(item.Text(), false); ok {
			region, prefecture = p.Region, p.JA
		}

		link := ""
		if cfg.Link.IsZero() {
			link = safeLink(item.Find("a[href]").First().AttrOr("href", ""), base)
		} else {
			spec := cfg.Link
			if spec.Attr == "" {
				spec.Attr = "href"
			}
			link = safeLink(extract(item, spec, false), base)
		}
		if link == "" {
			link = src.URL
		}

		for _, sc := range schedules {
			sc = extendEndFromURL(sc, link)
			key := fmt.Sprintf("%s|%s|%s", title, sc.Start.Format("2006-01-02"), venue)
			if seen[key] {
				continue
			}
			seen[key] = true
			events = append(events, ParsedEvent{
				Title:      truncateRunes(title, 255),
				Schedule:   sc,
				Region:     region,
				Prefecture: prefecture,
				Venue:      truncateRunes(venue, 255),
				SourceURL:  link,
			})
		}
	}
	return events, skipped
}
