package cos

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

var (
	// COCOFURI 的活动详情链接把日期写在 URL 里，例如 /event/hodogaya/20261128/index.html
	// 或跨日 /event/chinatown/20261226-27/index.html。
	reCocofuriEventDate = regexp.MustCompile(`/event/[^/]+/(\d{4})(\d{2})(\d{2})(?:-(\d{2}))?/`)
	reCocofuriMonth     = regexp.MustCompile(`(\d{1,2})\s*月`)
	reCocofuriDay       = regexp.MustCompile(`^(\d{1,2})\s*日`)
	reCocofuriDateHead  = regexp.MustCompile(`^\d{1,2}(?:月\d{1,2}日|日)(?:[（(][^）)]*[）)])?\s*`)
)

// parseCocofuriEvents 解析 cocofuri 的月度日历。
//
// 页面把月份写在 tab 表头，列内只写「２８日（土）」；因此按「列 -> 月份 -> 日」
// 组合日期，并用活动链接 URL 里的 yyyymmdd 校正和补全跨日范围。
// 没有详情链接（href="#" 或画廊页）的条目仍会保留，日期取列月份。
func parseCocofuriEvents(doc *goquery.Document, base *url.URL, src Source, now time.Time) ([]ParsedEvent, int) {
	defaultRegion, defaultPref, _ := ResolveLocation(src.DefaultRegion)

	// tab 表头的月份顺序与下方列一一对应。
	var months []int
	doc.Find("#schedule .b-tab_navigation li").Each(func(_ int, s *goquery.Selection) {
		m := reCocofuriMonth.FindStringSubmatch(fullWidth.Replace(cleanText(s.Text())))
		if m == nil {
			return
		}
		month, _ := strconv.Atoi(m[1])
		months = append(months, month)
	})

	var events []ParsedEvent
	seen := map[string]bool{}
	skipped := 0

	doc.Find("#schedule .b-tab_contents .column").Each(func(colIdx int, col *goquery.Selection) {
		month := 0
		if colIdx < len(months) {
			month = months[colIdx]
		}

		col.Find("p.c-enclosure > span").Each(func(_ int, line *goquery.Selection) {
			raw := cleanText(line.Text())
			if raw == "" {
				return
			}
			dayMatch := reCocofuriDay.FindStringSubmatch(fullWidth.Replace(raw))
			if dayMatch == nil {
				return
			}
			day, _ := strconv.Atoi(dayMatch[1])

			linkSel := line.Find("a[href]").First()
			venue := cleanCocofuriVenue(linkSel.Text())
			if venue == "" {
				venue = cleanCocofuriVenue(raw)
			}
			if venue == "" || isCocofuriNoise(venue) {
				return
			}

			link := safeLink(linkSel.AttrOr("href", ""), base)
			canonical := ""
			var start, end time.Time
			var ok bool
			if link != "" {
				if u, err := url.Parse(link); err == nil && isCocofuriHost(u.Hostname()) {
					if s, e, found := cocofuriURLDate(u); found {
						start, end, ok = s, e, true
						u.Fragment, u.RawQuery = "", ""
						canonical = u.String()
					}
				}
			}
			if !ok {
				if month == 0 {
					skipped++
					return
				}
				start, ok = inferYear(month, day, now)
				if !ok {
					skipped++
					return
				}
				end = start
				// 没有可用的详情页日期（href="#" / 画廊页）时，来源回退到日历页。
				canonical = src.URL
			}

			title := venue
			if !strings.Contains(title, "ココフリ") {
				title = "ココフリ at " + title
			}
			if canonical == "" {
				canonical = src.URL
			}

			// 同一个跨日活动在日历里会出现多行（26 日、27 日），按 URL 去重。
			key := canonical
			if canonical == src.URL {
				key = start.Format("2006-01-02") + "|" + venue
			}
			if seen[key] {
				return
			}
			seen[key] = true

			events = append(events, ParsedEvent{
				Title: truncateRunes(title, 255),
				Schedule: Schedule{
					Start:    start,
					End:      end,
					StartMin: -1,
					EndMin:   -1,
				},
				Region:     defaultRegion,
				Prefecture: defaultPref,
				Venue:      truncateRunes(venue, 255),
				SourceURL:  canonical,
			})
		})
	})
	return events, skipped
}

func isCocofuriHost(host string) bool {
	host = strings.ToLower(strings.TrimPrefix(host, "www."))
	return host == "cocofuri.net"
}

// cocofuriURLDate 从 /event/<slug>/YYYYMMDD[-DD]/ 中取日期；结束日小于开始日时跨月。
func cocofuriURLDate(u *url.URL) (time.Time, time.Time, bool) {
	m := reCocofuriEventDate.FindStringSubmatch(u.Path)
	if m == nil {
		return time.Time{}, time.Time{}, false
	}
	year, _ := strconv.Atoi(m[1])
	month, _ := strconv.Atoi(m[2])
	day, _ := strconv.Atoi(m[3])
	start, ok := civil(year, month, day)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	end := start
	if m[4] != "" {
		endDay, _ := strconv.Atoi(m[4])
		if endDay >= 1 && endDay <= 31 {
			end = time.Date(year, time.Month(month), endDay, 0, 0, 0, 0, time.UTC)
			if endDay < day {
				end = time.Date(year, time.Month(month)+1, endDay, 0, 0, 0, 0, time.UTC)
			}
			if end.Before(start) {
				end = start
			}
		}
	}
	return start, end, true
}

// cleanCocofuriVenue 去掉行首日期 / 星期和行尾的「開催」，只留下场地名。
func cleanCocofuriVenue(s string) string {
	s = fullWidth.Replace(cleanText(s))
	s = reCocofuriDateHead.ReplaceAllString(s, "")
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "開催"))
	return s
}

func isCocofuriNoise(s string) bool {
	switch s {
	case "詳しく見る", "続きを見る", "もっと見る", "イベント詳細":
		return true
	}
	return false
}
