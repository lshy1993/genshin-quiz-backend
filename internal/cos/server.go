package cos

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"go.uber.org/zap"

	"genshin-quiz/internal/authkeys"
	user_repo "genshin-quiz/internal/repository/user"
)

const (
	adminRole        = 1 // users.user_role: 1 = admin
	defaultInterval  = 720
	minInterval      = 10
	maxListLimit     = 200
	defaultListLimit = 50
	maxFeedEvents    = 5000
	feedPastDays     = 30
)

// Server 提供 cos 公共 API、ICS 订阅端点与 Admin API。
type Server struct {
	store     *Store
	crawler   *Crawler
	usersDB   *sql.DB // 用户账号所在的库，仅用于校验管理员身份
	log       *zap.Logger
	uidDomain string
}

func NewServer(store *Store, crawler *Crawler, usersDB *sql.DB, log *zap.Logger, uidDomain string) *Server {
	return &Server{store: store, crawler: crawler, usersDB: usersDB, log: log, uidDomain: uidDomain}
}

func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	// 网关不处理 CORS。接口只用 Bearer token、不依赖 Cookie，与 quiz 业务接口一致对任意来源开放。
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins: []string{"*"},
		AllowedMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{"Accept", "Authorization", "Content-Type", "If-None-Match"},
		ExposedHeaders: []string{"ETag"},
		MaxAge:         300,
	}))

	r.Get("/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "timestamp": time.Now().Format(time.RFC3339)})
	})

	r.Group(func(r chi.Router) {
		r.Use(middleware.Timeout(30 * time.Second))
		r.Get("/api/regions", s.handleRegions)
		r.Get("/api/events", s.handleEvents)
		r.Get("/calendar.ics", s.handleCalendar)
		r.Get("/calendar/{slug}.ics", s.handleCalendar)
	})

	r.Group(func(r chi.Router) {
		r.Use(s.requireAdmin)
		r.Get("/api/admin/sources", s.handleListSources)
		r.Post("/api/admin/sources", s.handleCreateSource)
		r.Put("/api/admin/sources/{id}", s.handleUpdateSource)
		r.Delete("/api/admin/sources/{id}", s.handleDeleteSource)
		// 抓取最长可能持续一分多钟，不套用普通请求超时
		r.Post("/api/admin/sources/{id}/run", s.handleRunSource)
		r.Get("/api/admin/events", s.handleAdminEvents)
		r.Patch("/api/admin/events/{id}", s.handleUpdateEvent)
	})
	return r
}

// ---- 通用 ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) serverError(w http.ResponseWriter, err error) {
	s.log.Error("request failed", zap.Error(err))
	writeError(w, http.StatusInternalServerError, "internal error")
}

// ---- 管理员鉴权 ----

// requireAdmin 校验 auth-service 签发的 ES256 token（经 JWKS 验证），并要求 users.user_role = 1。
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		token := strings.TrimPrefix(header, "Bearer ")
		if header == "" || token == header {
			writeError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		claims, err := authkeys.Verify(token)
		// 站外应用的受限 token（带 client_id）不能访问管理接口
		if err != nil || claims.ClientID != "" {
			writeError(w, http.StatusUnauthorized, "invalid token")
			return
		}
		user, err := user_repo.GetUserInfoByID(r.Context(), s.usersDB, claims.UserID)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "user not found")
			return
		}
		if user.UserRole != adminRole {
			writeError(w, http.StatusForbidden, "admin only")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---- 公共 API ----

func (s *Server) handleRegions(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSON(w, http.StatusOK, map[string]any{"regions": Regions()})
}

func parseDateParam(v string) (string, bool) {
	if v == "" {
		return "", true
	}
	if _, err := time.Parse("2006-01-02", v); err != nil {
		return "", false
	}
	return v, true
}

func ymd(t time.Time) string { return t.Format("2006-01-02") }

// resolveRange 把「今天 / 本周末 / 本月 / 即将到来」等快捷项换算为日期范围（Asia/Tokyo）。
func resolveRange(name string, now time.Time) (from, to string, ok bool) {
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	switch name {
	case "today":
		return ymd(day), ymd(day), true
	case "upcoming":
		return ymd(day), "", true
	case "weekend":
		weekday := int(day.Weekday())
		switch weekday {
		case int(time.Sunday):
			return ymd(day), ymd(day), true
		case int(time.Saturday):
			return ymd(day), ymd(day.AddDate(0, 0, 1)), true
		default:
			sat := day.AddDate(0, 0, int(time.Saturday)-weekday)
			return ymd(sat), ymd(sat.AddDate(0, 0, 1)), true
		}
	case "month":
		first := time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, time.UTC)
		return ymd(first), ymd(first.AddDate(0, 1, -1)), true
	}
	return "", "", false
}

// filterFromQuery 解析公共筛选参数：area（地区 / 都道府县 slug）、date、from、to、range、q。
func filterFromQuery(q url.Values, defaultFrom string) (EventFilter, string) {
	var f EventFilter
	if area := q.Get("area"); area != "" {
		region, pref, ok := ResolveSlug(area)
		if !ok {
			return f, "unknown area"
		}
		f.Region, f.Prefecture = region, pref
	}

	now := time.Now().In(jst)
	switch {
	case q.Get("date") != "":
		d, ok := parseDateParam(q.Get("date"))
		if !ok {
			return f, "invalid date"
		}
		f.From, f.To = d, d
	case q.Get("range") != "":
		from, to, ok := resolveRange(q.Get("range"), now)
		if !ok {
			return f, "invalid range"
		}
		f.From, f.To = from, to
	default:
		from, ok1 := parseDateParam(q.Get("from"))
		to, ok2 := parseDateParam(q.Get("to"))
		if !ok1 || !ok2 {
			return f, "invalid date"
		}
		f.From, f.To = from, to
		if f.From == "" && f.To == "" {
			f.From = defaultFrom
		}
	}
	if f.From != "" && f.To != "" && f.To < f.From {
		return f, "to is before from"
	}
	f.Query = q.Get("q")
	return f, ""
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, msg := filterFromQuery(q, ymd(today()))
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	f.Limit, f.Offset = defaultListLimit, 0
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		f.Limit = min(v, maxListLimit)
	}
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v > 0 {
		f.Offset = v
	}

	events, total, err := s.store.ListEvents(r.Context(), f)
	if err != nil {
		s.serverError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=60")
	writeJSON(w, http.StatusOK, map[string]any{
		"items": events, "total": total, "limit": f.Limit, "offset": f.Offset,
	})
}

// handleCalendar 提供 /calendar.ics 与 /calendar/{slug}.ics（slug 为地区或都道府县）。
func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	slug := chi.URLParam(r, "slug")
	calName, fileName := "Cosplay Events (Japan)", "cos-all.ics"

	// 地区只由路径决定，忽略 ?area=
	q.Del("area")
	// 订阅默认带上最近 30 天，方便日历里回看刚结束的活动
	f, msg := filterFromQuery(q, ymd(today().AddDate(0, 0, -feedPastDays)))
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if slug != "" {
		region, pref, ok := ResolveSlug(slug)
		if !ok {
			http.NotFound(w, r)
			return
		}
		f.Region, f.Prefecture = region, pref
		calName, fileName = "Cosplay Events - "+firstNonEmpty(pref, region), "cos-"+strings.ToLower(slug)+".ics"
	}
	f.Limit = maxFeedEvents

	events, _, err := s.store.ListEvents(r.Context(), f)
	if err != nil {
		s.serverError(w, err)
		return
	}
	body, err := BuildICS(events, calName, s.uidDomain)
	if err != nil {
		s.serverError(w, err)
		return
	}

	sum := sha256.Sum256([]byte(body))
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	h := w.Header()
	h.Set("Content-Type", "text/calendar; charset=utf-8")
	h.Set("Cache-Control", "public, max-age=3600")
	h.Set("ETag", etag)
	if q.Get("download") != "" {
		h.Set("Content-Disposition", `attachment; filename="`+fileName+`"`)
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write([]byte(body))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---- Admin：抓取源 ----

type sourceRequest struct {
	Name          *string         `json:"name"`
	URL           *string         `json:"url"`
	DefaultRegion *string         `json:"default_region"`
	ParserType    *string         `json:"parser_type"`
	ParserConfig  json.RawMessage `json:"parser_config"`
	Enabled       *bool           `json:"enabled"`
	IntervalMins  *int            `json:"interval_mins"`
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func sourceID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func validateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("url must be an absolute http(s) URL")
	}
	return nil
}

// normalizeDefaultRegion 把「关东」「千叶县」等写法统一为库内日文名；留空表示不设默认地区。
func normalizeDefaultRegion(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	region, pref, ok := ResolveLocation(v)
	if !ok {
		return "", errors.New("unknown default_region")
	}
	return firstNonEmpty(pref, region), nil
}

func (s *Server) handleListSources(w http.ResponseWriter, r *http.Request) {
	sources, err := s.store.ListSources(r.Context())
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": sources, "parser_types": ParserTypes()})
}

func (s *Server) handleCreateSource(w http.ResponseWriter, r *http.Request) {
	var req sourceRequest
	if !decodeBody(w, r, &req) {
		return
	}
	in := SourceInput{Enabled: true, IntervalMins: defaultInterval, ParserType: "default", ParserConfig: []byte("{}")}
	if req.Name == nil || strings.TrimSpace(*req.Name) == "" || len([]rune(*req.Name)) > 120 {
		writeError(w, http.StatusBadRequest, "name is required (max 120 chars)")
		return
	}
	in.Name = strings.TrimSpace(*req.Name)
	if req.URL == nil {
		writeError(w, http.StatusBadRequest, "url is required")
		return
	}
	in.URL = strings.TrimSpace(*req.URL)
	if err := validateURL(in.URL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.DefaultRegion != nil {
		region, err := normalizeDefaultRegion(*req.DefaultRegion)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		in.DefaultRegion = region
	}
	if req.ParserType != nil {
		in.ParserType = *req.ParserType
	}
	if len(req.ParserConfig) > 0 && string(req.ParserConfig) != "null" {
		in.ParserConfig = req.ParserConfig
	}
	if err := ValidateParserConfig(in.ParserType, in.ParserConfig); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Enabled != nil {
		in.Enabled = *req.Enabled
	}
	if req.IntervalMins != nil {
		in.IntervalMins = *req.IntervalMins
	}
	if in.IntervalMins < minInterval {
		writeError(w, http.StatusBadRequest, "interval_mins must be at least "+strconv.Itoa(minInterval))
		return
	}

	src, err := s.store.CreateSource(r.Context(), in)
	if IsUniqueViolation(err) {
		writeError(w, http.StatusConflict, "a source with this url already exists")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, src)
}

func (s *Server) handleUpdateSource(w http.ResponseWriter, r *http.Request) {
	id, ok := sourceID(w, r)
	if !ok {
		return
	}
	var req sourceRequest
	if !decodeBody(w, r, &req) {
		return
	}
	existing, err := s.store.GetSource(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "source not found")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}

	patch := SourcePatch{Enabled: req.Enabled, IntervalMins: req.IntervalMins, ParserType: req.ParserType}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || len([]rune(name)) > 120 {
			writeError(w, http.StatusBadRequest, "name must be 1-120 chars")
			return
		}
		patch.Name = &name
	}
	if req.URL != nil {
		u := strings.TrimSpace(*req.URL)
		if err := validateURL(u); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		patch.URL = &u
	}
	if req.DefaultRegion != nil {
		region, err := normalizeDefaultRegion(*req.DefaultRegion)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		patch.DefaultRegion = &region
	}
	if len(req.ParserConfig) > 0 {
		patch.ParserConfig = req.ParserConfig
		if string(req.ParserConfig) == "null" {
			patch.ParserConfig = []byte("{}")
		}
	}
	if req.IntervalMins != nil && *req.IntervalMins < minInterval {
		writeError(w, http.StatusBadRequest, "interval_mins must be at least "+strconv.Itoa(minInterval))
		return
	}

	effType, effConfig := existing.ParserType, []byte(existing.ParserConfig)
	if patch.ParserType != nil {
		effType = *patch.ParserType
	}
	if patch.ParserConfig != nil {
		effConfig = patch.ParserConfig
	}
	if err := ValidateParserConfig(effType, effConfig); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	src, err := s.store.UpdateSource(r.Context(), id, patch)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "source not found")
	case IsUniqueViolation(err):
		writeError(w, http.StatusConflict, "a source with this url already exists")
	case err != nil:
		s.serverError(w, err)
	default:
		writeJSON(w, http.StatusOK, src)
	}
}

func (s *Server) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	id, ok := sourceID(w, r)
	if !ok {
		return
	}
	err := s.store.DeleteSource(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "source not found")
	case err != nil:
		s.serverError(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleRunSource 立即抓取一个源；?dry_run=true 只解析并返回预览，不写库。
func (s *Server) handleRunSource(w http.ResponseWriter, r *http.Request) {
	id, ok := sourceID(w, r)
	if !ok {
		return
	}
	src, err := s.store.GetSource(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "source not found")
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 100*time.Second)
	defer cancel()
	dryRun, _ := strconv.ParseBool(r.URL.Query().Get("dry_run"))
	res, err := s.crawler.RunSource(ctx, src, dryRun)
	if errors.Is(err, ErrBusy) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- Admin：活动编辑 ----

// handleAdminEvents 列出所有状态的活动（包括隐藏 / 待审核），供后台编辑。
func (s *Server) handleAdminEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := EventFilter{
		AllStatuses: true,
		Query:       q.Get("q"),
		Status:      strings.TrimSpace(q.Get("status")),
	}
	if f.Status != "" && !allowedEventStatuses[f.Status] {
		writeError(w, http.StatusBadRequest, "invalid status")
		return
	}
	if v := q.Get("source_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, "invalid source_id")
			return
		}
		f.SourceID = id
	}
	var ok bool
	if f.From, ok = parseDateParam(q.Get("from")); !ok {
		writeError(w, http.StatusBadRequest, "invalid from")
		return
	}
	if f.To, ok = parseDateParam(q.Get("to")); !ok {
		writeError(w, http.StatusBadRequest, "invalid to")
		return
	}
	if f.From != "" && f.To != "" && f.To < f.From {
		writeError(w, http.StatusBadRequest, "to is before from")
		return
	}
	f.Limit = defaultListLimit
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 {
		f.Limit = min(v, maxListLimit)
	}
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v > 0 {
		f.Offset = v
	}

	events, total, err := s.store.ListEvents(r.Context(), f)
	if err != nil {
		s.serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": events, "total": total, "limit": f.Limit, "offset": f.Offset,
	})
}

func (s *Server) handleUpdateEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := sourceID(w, r)
	if !ok {
		return
	}
	var patch EventPatch
	if !decodeBody(w, r, &patch) {
		return
	}
	e, err := s.store.UpdateEvent(r.Context(), id, patch)
	switch {
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "event not found")
	case errors.Is(err, ErrInvalidEvent):
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), ErrInvalidEvent.Error()+": "))
	case err != nil:
		s.serverError(w, err)
	default:
		writeJSON(w, http.StatusOK, e)
	}
}
