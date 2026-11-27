package cos

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/lib/pq"
	"golang.org/x/text/unicode/norm"
)

var ErrNotFound = errors.New("not found")

// ErrInvalidEvent 表示管理员提交的事件字段不合法（返回 400，而不是 500）。
var ErrInvalidEvent = errors.New("invalid event")

// Store 封装 cos 数据库访问。
type Store struct {
	db *sql.DB
}

func NewStore(db *sql.DB) *Store { return &Store{db: db} }

func IsUniqueViolation(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "23505"
}

// ---- 去重指纹 ----

// normalizeText 做 NFKC 折叠（全角 / 半角统一）、转小写，并去掉空白与标点，
// 让同一活动在不同来源里的细微写法差异得到相同指纹。
func normalizeText(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKC.String(s) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// DedupKey 由规范化标题 + 开始日期 + 规范化会场生成，也是 ICS UID 的来源。
func DedupKey(title, startDate, venue string) string {
	sum := sha256.Sum256([]byte(normalizeText(title) + "|" + startDate + "|" + normalizeText(venue)))
	return hex.EncodeToString(sum[:])
}

func formatMinutes(min int) string {
	if min < 0 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d", min/60, min%60)
}

// ---- 抓取源 ----

const sourceColumns = `id, name, url, COALESCE(default_region, ''), parser_type, parser_config,
	enabled, interval_mins, last_run_at, COALESCE(last_status, ''), COALESCE(last_error, ''),
	last_event_count, created_at, updated_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanSource(row rowScanner) (Source, error) {
	var s Source
	var lastRun sql.NullTime
	var cfg []byte
	err := row.Scan(&s.ID, &s.Name, &s.URL, &s.DefaultRegion, &s.ParserType, &cfg,
		&s.Enabled, &s.IntervalMins, &lastRun, &s.LastStatus, &s.LastError,
		&s.LastEventCount, &s.CreatedAt, &s.UpdatedAt)
	if err != nil {
		return s, err
	}
	s.ParserConfig = cfg
	if lastRun.Valid {
		t := lastRun.Time
		s.LastRunAt = &t
	}
	return s, nil
}

func (s *Store) querySources(ctx context.Context, query string, args ...any) ([]Source, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Source{}
	for rows.Next() {
		src, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

func (s *Store) ListSources(ctx context.Context) ([]Source, error) {
	return s.querySources(ctx, `SELECT `+sourceColumns+` FROM crawl_sources ORDER BY id`)
}

func (s *Store) GetSource(ctx context.Context, id int64) (Source, error) {
	src, err := scanSource(s.db.QueryRowContext(ctx,
		`SELECT `+sourceColumns+` FROM crawl_sources WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return src, ErrNotFound
	}
	return src, err
}

// DueSources 返回已启用且到达抓取间隔的抓取源。
func (s *Store) DueSources(ctx context.Context) ([]Source, error) {
	return s.querySources(ctx, `SELECT `+sourceColumns+` FROM crawl_sources
		WHERE enabled AND (last_run_at IS NULL OR last_run_at + make_interval(mins => interval_mins) <= NOW())
		ORDER BY last_run_at NULLS FIRST, id`)
}

type SourceInput struct {
	Name          string
	URL           string
	DefaultRegion string
	ParserType    string
	ParserConfig  []byte
	Enabled       bool
	IntervalMins  int
}

func (s *Store) CreateSource(ctx context.Context, in SourceInput) (Source, error) {
	return scanSource(s.db.QueryRowContext(ctx, `
		INSERT INTO crawl_sources (name, url, default_region, parser_type, parser_config, enabled, interval_mins)
		VALUES ($1, $2, NULLIF($3, ''), $4, $5::jsonb, $6, $7)
		RETURNING `+sourceColumns,
		in.Name, in.URL, in.DefaultRegion, in.ParserType, string(in.ParserConfig), in.Enabled, in.IntervalMins))
}

// SourcePatch 的 nil 字段表示不修改。
type SourcePatch struct {
	Name          *string
	URL           *string
	DefaultRegion *string
	ParserType    *string
	ParserConfig  []byte
	Enabled       *bool
	IntervalMins  *int
}

func (s *Store) UpdateSource(ctx context.Context, id int64, p SourcePatch) (Source, error) {
	var cfg any
	if p.ParserConfig != nil {
		cfg = string(p.ParserConfig)
	}
	src, err := scanSource(s.db.QueryRowContext(ctx, `
		UPDATE crawl_sources SET
			name = COALESCE($2, name),
			url = COALESCE($3, url),
			default_region = CASE WHEN $4::text IS NULL THEN default_region ELSE NULLIF($4::text, '') END,
			parser_type = COALESCE($5, parser_type),
			parser_config = COALESCE($6::jsonb, parser_config),
			enabled = COALESCE($7, enabled),
			interval_mins = COALESCE($8, interval_mins),
			updated_at = NOW()
		WHERE id = $1
		RETURNING `+sourceColumns,
		id, p.Name, p.URL, p.DefaultRegion, p.ParserType, cfg, p.Enabled, p.IntervalMins))
	if errors.Is(err, sql.ErrNoRows) {
		return src, ErrNotFound
	}
	return src, err
}

func (s *Store) DeleteSource(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM crawl_sources WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) RecordRun(ctx context.Context, id int64, status, errMsg string, count int) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE crawl_sources
		SET last_run_at = NOW(), last_status = $2, last_error = NULLIF($3, ''), last_event_count = $4
		WHERE id = $1`, id, status, truncateRunes(errMsg, 1000), count)
	return err
}

// ---- 活动 ----

// UpsertEvents 按 dedup_key 写入抓取到的活动：已存在则更新（不会覆盖社区投稿或已被驳回的状态），
// 内容无变化时不改动 updated_at，保持 ICS 的 DTSTAMP 稳定。
func (s *Store) UpsertEvents(
	ctx context.Context,
	sourceID int64,
	events []ParsedEvent,
) (created, updated int, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO events (dedup_key, title, start_date, end_date, start_time, end_time, is_all_day,
			region, prefecture, venue, source_url, origin_type, source_id, status)
		VALUES ($1, $2, $3::date, $4::date, $5::time, $6::time, $7,
			NULLIF($8, ''), NULLIF($9, ''), NULLIF($10, ''), NULLIF($11, ''), 'crawler', $12, 'published')
		ON CONFLICT (dedup_key) DO UPDATE SET
			title = EXCLUDED.title, end_date = EXCLUDED.end_date,
			start_time = EXCLUDED.start_time, end_time = EXCLUDED.end_time, is_all_day = EXCLUDED.is_all_day,
			region = EXCLUDED.region, prefecture = EXCLUDED.prefecture, venue = EXCLUDED.venue,
			source_url = EXCLUDED.source_url, source_id = EXCLUDED.source_id, updated_at = NOW()
		WHERE events.origin_type = 'crawler' AND NOT events.manual_override AND (
			events.title, events.end_date, events.start_time, events.end_time, events.is_all_day,
			events.region, events.prefecture, events.venue, events.source_url, events.source_id
		) IS DISTINCT FROM (
			EXCLUDED.title, EXCLUDED.end_date, EXCLUDED.start_time, EXCLUDED.end_time, EXCLUDED.is_all_day,
			EXCLUDED.region, EXCLUDED.prefecture, EXCLUDED.venue, EXCLUDED.source_url, EXCLUDED.source_id
		)
		RETURNING (xmax = 0)`)
	if err != nil {
		return 0, 0, err
	}
	defer stmt.Close()

	for _, e := range events {
		sc := e.Schedule
		startDate := sc.Start.Format("2006-01-02")
		var startTime, endTime any
		if v := formatMinutes(sc.StartMin); v != "" {
			startTime = v
		}
		if v := formatMinutes(sc.EndMin); v != "" {
			endTime = v
		}
		var inserted bool
		err := stmt.QueryRowContext(ctx,
			DedupKey(e.Title, startDate, e.Venue), e.Title, startDate, sc.End.Format("2006-01-02"),
			startTime, endTime, sc.AllDay(), e.Region, e.Prefecture, e.Venue, e.SourceURL, sourceID,
		).Scan(&inserted)
		switch {
		case errors.Is(err, sql.ErrNoRows): // 无变化
		case err != nil:
			return 0, 0, err
		case inserted:
			created++
		default:
			updated++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return created, updated, nil
}

type EventFilter struct {
	Region     string
	Prefecture string
	From       string // YYYY-MM-DD，活动结束日不早于此日
	To         string // YYYY-MM-DD，活动开始日不晚于此日
	Query      string
	// AllStatuses 为 true 时后台可以看到隐藏 / 待审核等活动；公共 API 保持只返回 published。
	AllStatuses bool
	Status      string
	SourceID    int64
	Limit       int
	Offset      int
}

func (f EventFilter) where() (string, []any) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args))))
	}
	if !f.AllStatuses {
		conds = append(conds, "status = 'published'")
	} else if f.Status != "" {
		add("status = ?", f.Status)
	}
	if f.SourceID > 0 {
		add("source_id = ?", f.SourceID)
	}
	if f.Prefecture != "" {
		add("prefecture = ?", f.Prefecture)
	}
	if f.Region != "" {
		add("region = ?", f.Region)
	}
	if f.From != "" {
		add("end_date >= ?::date", f.From)
	}
	if f.To != "" {
		add("start_date <= ?::date", f.To)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
		args = append(args, pattern)
		n := len(args)
		conds = append(conds, fmt.Sprintf("(title ILIKE $%d OR venue ILIKE $%d)", n, n))
	}
	if len(conds) == 0 {
		conds = append(conds, "TRUE")
	}
	return strings.Join(conds, " AND "), args
}

const eventColumns = `id, dedup_key, title, start_date::text, end_date::text,
	COALESCE(to_char(start_time, 'HH24:MI'), ''), COALESCE(to_char(end_time, 'HH24:MI'), ''),
	is_all_day, timezone, COALESCE(region, ''), COALESCE(prefecture, ''), COALESCE(venue, ''),
	COALESCE(source_url, ''), origin_type, source_id, status, manual_override, created_at, updated_at`

func scanEvent(row rowScanner) (Event, error) {
	var e Event
	var sourceID sql.NullInt64
	if err := row.Scan(&e.ID, &e.DedupKey, &e.Title, &e.StartDate, &e.EndDate, &e.StartTime, &e.EndTime,
		&e.IsAllDay, &e.Timezone, &e.Region, &e.Prefecture, &e.Venue, &e.SourceURL,
		&e.OriginType, &sourceID, &e.Status, &e.ManualOverride, &e.CreatedAt, &e.UpdatedAt); err != nil {
		return Event{}, err
	}
	if sourceID.Valid {
		e.SourceID = &sourceID.Int64
	}
	return e, nil
}

func (s *Store) ListEvents(ctx context.Context, f EventFilter) ([]Event, int, error) {
	where, args := f.where()

	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	query := `SELECT ` + eventColumns + ` FROM events WHERE ` + where +
		` ORDER BY start_date, start_time NULLS FIRST, id`
	if f.Limit > 0 {
		args = append(args, f.Limit, f.Offset)
		query += fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := []Event{}
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func (s *Store) GetEvent(ctx context.Context, id int64) (Event, error) {
	e, err := scanEvent(s.db.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM events WHERE id = $1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Event{}, ErrNotFound
	}
	return e, err
}

// EventPatch 中为 nil 的字段表示不修改；编辑任何字段都会自动把 manual_override 置为 true。
type EventPatch struct {
	Title          *string `json:"title"`
	StartDate      *string `json:"start_date"`
	EndDate        *string `json:"end_date"`
	StartTime      *string `json:"start_time"`
	EndTime        *string `json:"end_time"`
	IsAllDay       *bool   `json:"is_all_day"`
	Region         *string `json:"region"`
	Prefecture     *string `json:"prefecture"`
	Venue          *string `json:"venue"`
	Status         *string `json:"status"`
	ManualOverride *bool   `json:"manual_override"`
}

var allowedEventStatuses = map[string]bool{
	StatusPublished:     true,
	StatusHidden:        true,
	StatusPendingReview: true,
	StatusRejected:      true,
}

// UpdateEvent 读取当前值、应用补丁后整体校验并写回。
// dedup_key 故意保持不变：这样抓取任务仍能匹配到同一行，并通过 manual_override 跳过覆盖。
func (s *Store) UpdateEvent(ctx context.Context, id int64, p EventPatch) (Event, error) {
	cur, err := s.GetEvent(ctx, id)
	if err != nil {
		return Event{}, err
	}

	if p.Title != nil {
		cur.Title = cleanText(*p.Title)
	}
	if p.StartDate != nil {
		cur.StartDate = strings.TrimSpace(*p.StartDate)
	}
	if p.EndDate != nil {
		cur.EndDate = strings.TrimSpace(*p.EndDate)
	}
	if p.StartTime != nil {
		cur.StartTime = strings.TrimSpace(*p.StartTime)
	}
	if p.EndTime != nil {
		cur.EndTime = strings.TrimSpace(*p.EndTime)
	}
	if p.IsAllDay != nil {
		cur.IsAllDay = *p.IsAllDay
	}
	if p.Region != nil {
		cur.Region = normalizeRegionText(*p.Region)
	}
	if p.Prefecture != nil {
		cur.Prefecture = normalizeRegionText(*p.Prefecture)
	}
	// 都道府县已知时补全地区，避免只填一个字段导致筛选不生效。
	if p.Region != nil || p.Prefecture != nil {
		if cur.Prefecture != "" {
			if region, pref, ok := ResolveLocation(cur.Prefecture); ok {
				cur.Region, cur.Prefecture = region, pref
			}
		} else if cur.Region != "" {
			if region, _, ok := ResolveLocation(cur.Region); ok {
				cur.Region = region
			}
		}
	}
	if p.Venue != nil {
		cur.Venue = cleanText(*p.Venue)
	}
	if p.Status != nil {
		cur.Status = strings.TrimSpace(*p.Status)
	}
	// 默认锁住人工修改；显式传 false 表示解除锁定，下一次抓取可以覆盖。
	cur.ManualOverride = true
	if p.ManualOverride != nil {
		cur.ManualOverride = *p.ManualOverride
	}

	if err := validateEvent(&cur); err != nil {
		return Event{}, err
	}

	e, err := scanEvent(s.db.QueryRowContext(ctx, `
		UPDATE events SET title = $2, start_date = $3::date, end_date = $4::date,
			start_time = NULLIF($5, '')::time, end_time = NULLIF($6, '')::time,
			is_all_day = $7, region = NULLIF($8, ''), prefecture = NULLIF($9, ''),
			venue = NULLIF($10, ''), status = $11, manual_override = $12, updated_at = NOW()
		WHERE id = $1
		RETURNING `+eventColumns,
		id, cur.Title, cur.StartDate, cur.EndDate, cur.StartTime, cur.EndTime,
		cur.IsAllDay, cur.Region, cur.Prefecture, cur.Venue, cur.Status, cur.ManualOverride,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return Event{}, ErrNotFound
	}
	return e, err
}

func normalizeRegionText(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	// 已知写法统一成库内日文名，无法识别时保留管理员输入。
	if region, pref, ok := ResolveLocation(v); ok {
		return firstNonEmpty(pref, region)
	}
	return v
}

func validateEvent(e *Event) error {
	if e.Title == "" {
		return fmt.Errorf("%w: title is required", ErrInvalidEvent)
	}
	if len([]rune(e.Title)) > 255 {
		return fmt.Errorf("%w: title is too long (max 255 chars)", ErrInvalidEvent)
	}
	start, err := time.Parse("2006-01-02", e.StartDate)
	if err != nil {
		return fmt.Errorf("%w: invalid start_date", ErrInvalidEvent)
	}
	end, err := time.Parse("2006-01-02", e.EndDate)
	if err != nil {
		return fmt.Errorf("%w: invalid end_date", ErrInvalidEvent)
	}
	if end.Before(start) {
		return fmt.Errorf("%w: end_date is before start_date", ErrInvalidEvent)
	}
	if e.StartTime != "" && !validClock(e.StartTime) {
		return fmt.Errorf("%w: invalid start_time", ErrInvalidEvent)
	}
	if e.EndTime != "" && !validClock(e.EndTime) {
		return fmt.Errorf("%w: invalid end_time", ErrInvalidEvent)
	}
	if e.IsAllDay {
		e.StartTime, e.EndTime = "", ""
	}
	if len([]rune(e.Region)) > 32 || len([]rune(e.Prefecture)) > 32 {
		return fmt.Errorf("%w: region or prefecture is too long", ErrInvalidEvent)
	}
	if len([]rune(e.Venue)) > 255 {
		return fmt.Errorf("%w: venue is too long (max 255 chars)", ErrInvalidEvent)
	}
	if !allowedEventStatuses[e.Status] {
		return fmt.Errorf("%w: invalid status", ErrInvalidEvent)
	}
	return nil
}

func validClock(v string) bool {
	_, err := time.Parse("15:04", v)
	return err == nil
}

func today() time.Time {
	n := time.Now().In(jst)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}
