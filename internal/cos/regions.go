package cos

import (
	"sort"
	"strings"
)

// Prefecture 与 Region 的 JA 名称是库内存储值；ZH 仅用于展示与别名识别。
type Prefecture struct {
	JA     string `json:"ja"`
	ZH     string `json:"zh"`
	Slug   string `json:"slug"`
	Region string `json:"region"` // Region.JA
}

type Region struct {
	JA          string       `json:"ja"`
	ZH          string       `json:"zh"`
	Slug        string       `json:"slug"`
	Prefectures []Prefecture `json:"prefectures"`
}

var regionDefs = []struct{ ja, zh, slug string }{
	{"北海道", "北海道", "hokkaido"},
	{"東北", "东北", "tohoku"},
	{"関東", "关东", "kanto"},
	{"中部", "中部", "chubu"},
	{"近畿", "近畿", "kansai"},
	{"中国", "中国地方", "chugoku"},
	{"四国", "四国", "shikoku"},
	{"九州・沖縄", "九州·冲绳", "kyushu"},
}

// 按 JIS 编码顺序排列。
var prefectureList = []Prefecture{
	{"北海道", "北海道", "hokkaido", "北海道"},
	{"青森県", "青森县", "aomori", "東北"},
	{"岩手県", "岩手县", "iwate", "東北"},
	{"宮城県", "宫城县", "miyagi", "東北"},
	{"秋田県", "秋田县", "akita", "東北"},
	{"山形県", "山形县", "yamagata", "東北"},
	{"福島県", "福岛县", "fukushima", "東北"},
	{"茨城県", "茨城县", "ibaraki", "関東"},
	{"栃木県", "栃木县", "tochigi", "関東"},
	{"群馬県", "群马县", "gunma", "関東"},
	{"埼玉県", "埼玉县", "saitama", "関東"},
	{"千葉県", "千叶县", "chiba", "関東"},
	{"東京都", "东京都", "tokyo", "関東"},
	{"神奈川県", "神奈川县", "kanagawa", "関東"},
	{"新潟県", "新潟县", "niigata", "中部"},
	{"富山県", "富山县", "toyama", "中部"},
	{"石川県", "石川县", "ishikawa", "中部"},
	{"福井県", "福井县", "fukui", "中部"},
	{"山梨県", "山梨县", "yamanashi", "中部"},
	{"長野県", "长野县", "nagano", "中部"},
	{"岐阜県", "岐阜县", "gifu", "中部"},
	{"静岡県", "静冈县", "shizuoka", "中部"},
	{"愛知県", "爱知县", "aichi", "中部"},
	{"三重県", "三重县", "mie", "近畿"},
	{"滋賀県", "滋贺县", "shiga", "近畿"},
	{"京都府", "京都府", "kyoto", "近畿"},
	{"大阪府", "大阪府", "osaka", "近畿"},
	{"兵庫県", "兵库县", "hyogo", "近畿"},
	{"奈良県", "奈良县", "nara", "近畿"},
	{"和歌山県", "和歌山县", "wakayama", "近畿"},
	{"鳥取県", "鸟取县", "tottori", "中国"},
	{"島根県", "岛根县", "shimane", "中国"},
	{"岡山県", "冈山县", "okayama", "中国"},
	{"広島県", "广岛县", "hiroshima", "中国"},
	{"山口県", "山口县", "yamaguchi", "中国"},
	{"徳島県", "德岛县", "tokushima", "四国"},
	{"香川県", "香川县", "kagawa", "四国"},
	{"愛媛県", "爱媛县", "ehime", "四国"},
	{"高知県", "高知县", "kochi", "四国"},
	{"福岡県", "福冈县", "fukuoka", "九州・沖縄"},
	{"佐賀県", "佐贺县", "saga", "九州・沖縄"},
	{"長崎県", "长崎县", "nagasaki", "九州・沖縄"},
	{"熊本県", "熊本县", "kumamoto", "九州・沖縄"},
	{"大分県", "大分县", "oita", "九州・沖縄"},
	{"宮崎県", "宫崎县", "miyazaki", "九州・沖縄"},
	{"鹿児島県", "鹿儿岛县", "kagoshima", "九州・沖縄"},
	{"沖縄県", "冲绳县", "okinawa", "九州・沖縄"},
}

// 简体 / 繁体字形折叠为日文新字体，仅用于匹配，不改变原文。
var kanjiFold = strings.NewReplacer(
	"县", "県", "縣", "県", "叶", "葉", "马", "馬", "冈", "岡", "广", "広", "廣", "広",
	"东", "東", "宫", "宮", "贺", "賀", "长", "長", "鸟", "鳥", "爱", "愛", "库", "庫",
	"冲", "沖", "绳", "縄", "繩", "縄", "儿", "児", "兒", "児", "岛", "島", "德", "徳",
	"关", "関", "關", "関",
)

func foldKanji(s string) string { return kanjiFold.Replace(s) }

var (
	prefByJA    = map[string]Prefecture{}
	prefBySlug  = map[string]Prefecture{}
	regionByJA  = map[string]*Region{}
	regionBySlg = map[string]*Region{}
	regionList  []Region
	// 完整名称（含 都道府県 后缀）与词干，按长度降序，保证先匹配更具体的名称。
	prefFullNames []string
	prefStems     []string
	stemToPref    = map[string]Prefecture{}
	regionAliases = map[string]string{}
)

func init() {
	for _, d := range regionDefs {
		regionList = append(regionList, Region{JA: d.ja, ZH: d.zh, Slug: d.slug})
	}
	for i := range regionList {
		r := &regionList[i]
		regionByJA[r.JA] = r
		regionBySlg[r.Slug] = r
	}
	for _, p := range prefectureList {
		prefByJA[p.JA] = p
		prefBySlug[p.Slug] = p
		r := regionByJA[p.Region]
		r.Prefectures = append(r.Prefectures, p)
		prefFullNames = append(prefFullNames, p.JA)
		stem := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(p.JA, "県"), "府"), "都")
		if p.JA == "北海道" {
			stem = "北海道"
		}
		stemToPref[stem] = p
		prefStems = append(prefStems, stem)
	}
	byLenDesc := func(s []string) {
		sort.SliceStable(s, func(i, j int) bool { return len([]rune(s[i])) > len([]rune(s[j])) })
	}
	byLenDesc(prefFullNames)
	byLenDesc(prefStems)

	for _, r := range regionList {
		regionAliases[r.JA] = r.JA
		regionAliases[foldKanji(r.ZH)] = r.JA
	}
	for alias, ja := range map[string]string{
		"关东": "関東", "関東": "関東", "关西": "近畿", "関西": "近畿", "九州": "九州・沖縄",
		"沖縄": "九州・沖縄", "冲绳": "九州・沖縄", "中国地方": "中国", "東北地方": "東北", "东北地方": "東北",
		"首都圈": "関東", "首都圏": "関東",
	} {
		regionAliases[foldKanji(alias)] = ja
	}
}

func Regions() []Region { return regionList }

func PrefectureByJA(ja string) (Prefecture, bool) {
	p, ok := prefByJA[ja]
	return p, ok
}

// DetectPrefecture 在文本中寻找都道府县。allowStem 允许匹配不带后缀的简称（如「東京」），
// 只应对地区 / 会场这类短字段开启，避免在长文本里误判。
func DetectPrefecture(text string, allowStem bool) (Prefecture, bool) {
	folded := foldKanji(text)
	for _, name := range prefFullNames {
		if strings.Contains(folded, name) {
			return prefByJA[name], true
		}
	}
	if allowStem {
		for _, stem := range prefStems {
			if strings.Contains(folded, stem) {
				return stemToPref[stem], true
			}
		}
	}
	return Prefecture{}, false
}

// ResolveLocation 把管理员填写的地区提示（如「关东」「千叶县」）归一化为库内存储值。
func ResolveLocation(text string) (region, prefecture string, ok bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", "", false
	}
	if p, found := DetectPrefecture(text, true); found {
		return p.Region, p.JA, true
	}
	if ja, found := regionAliases[foldKanji(text)]; found {
		return ja, "", true
	}
	return "", "", false
}

// ResolveSlug 把订阅 / 筛选用的 slug 解析为地区或都道府县。
func ResolveSlug(slug string) (region, prefecture string, ok bool) {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if p, found := prefBySlug[slug]; found {
		return "", p.JA, true
	}
	if r, found := regionBySlg[slug]; found {
		return r.JA, "", true
	}
	return "", "", false
}

// RegionOfPrefecture 返回都道府县所属地区。
func RegionOfPrefecture(prefecture string) string {
	return prefByJA[prefecture].Region
}
