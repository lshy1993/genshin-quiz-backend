package cos

import (
	"encoding/json"
	"time"
)

// 日本不实行夏令时，固定偏移即可，同时避免精简镜像缺少 tzdata。
var jst = time.FixedZone("Asia/Tokyo", 9*60*60)

const (
	OriginCrawler   = "crawler"
	OriginCommunity = "community"

	StatusPublished     = "published"
	StatusPendingReview = "pending_review"
	StatusRejected      = "rejected"
	StatusHidden        = "hidden"

	RunSuccess = "success"
	RunFailed  = "failed"
	RunPartial = "partial"
)

type Source struct {
	ID             int64           `json:"id"`
	Name           string          `json:"name"`
	URL            string          `json:"url"`
	DefaultRegion  string          `json:"default_region"`
	ParserType     string          `json:"parser_type"`
	ParserConfig   json.RawMessage `json:"parser_config"`
	Enabled        bool            `json:"enabled"`
	IntervalMins   int             `json:"interval_mins"`
	LastRunAt      *time.Time      `json:"last_run_at"`
	LastStatus     string          `json:"last_status"`
	LastError      string          `json:"last_error"`
	LastEventCount int             `json:"last_event_count"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

// Event 对外展示的活动。日期 / 时间为 Asia/Tokyo 本地值，格式 YYYY-MM-DD / HH:MM。
type Event struct {
	ID         int64  `json:"id"`
	DedupKey   string `json:"dedup_key"`
	Title      string `json:"title"`
	StartDate  string `json:"start_date"`
	EndDate    string `json:"end_date"`
	StartTime  string `json:"start_time,omitempty"`
	EndTime    string `json:"end_time,omitempty"`
	IsAllDay   bool   `json:"is_all_day"`
	Timezone   string `json:"timezone"`
	Region     string `json:"region,omitempty"`
	Prefecture string `json:"prefecture,omitempty"`
	Venue      string `json:"venue,omitempty"`
	SourceURL  string `json:"source_url,omitempty"`
	OriginType string `json:"origin_type"`
	SourceID   *int64 `json:"source_id,omitempty"`
	// ManualOverride 表示管理员手动改过这条活动；抓取任务不会覆盖它。
	ManualOverride bool      `json:"manual_override"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// ParsedEvent 是解析器产出的、尚未入库的活动。
type ParsedEvent struct {
	Title      string
	Schedule   Schedule
	Region     string
	Prefecture string
	Venue      string
	SourceURL  string
}

// RunResult 一次抓取的结果摘要。
type RunResult struct {
	SourceID int64         `json:"source_id"`
	Status   string        `json:"status"`
	Found    int           `json:"found"`
	Created  int           `json:"created"`
	Updated  int           `json:"updated"`
	Error    string        `json:"error,omitempty"`
	DryRun   bool          `json:"dry_run"`
	Preview  []PreviewItem `json:"preview,omitempty"`
}

type PreviewItem struct {
	Title      string `json:"title"`
	StartDate  string `json:"start_date"`
	EndDate    string `json:"end_date"`
	StartTime  string `json:"start_time,omitempty"`
	EndTime    string `json:"end_time,omitempty"`
	IsAllDay   bool   `json:"is_all_day"`
	Prefecture string `json:"prefecture,omitempty"`
	Venue      string `json:"venue,omitempty"`
	SourceURL  string `json:"source_url,omitempty"`
}
