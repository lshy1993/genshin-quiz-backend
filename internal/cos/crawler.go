package cos

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"
)

var ErrBusy = errors.New("source is already being crawled")

// Crawler 串起 抓取 → 解析 → 入库，并记录每个抓取源的运行状态。
type Crawler struct {
	store   *Store
	fetcher *Fetcher
	log     *zap.Logger

	mu      sync.Mutex
	running map[int64]bool
}

func NewCrawler(store *Store, fetcher *Fetcher, log *zap.Logger) *Crawler {
	return &Crawler{store: store, fetcher: fetcher, log: log, running: map[int64]bool{}}
}

func (c *Crawler) acquire(id int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running[id] {
		return false
	}
	c.running[id] = true
	return true
}

func (c *Crawler) release(id int64) {
	c.mu.Lock()
	delete(c.running, id)
	c.mu.Unlock()
}

const previewLimit = 100

// RunSource 抓取一个源。dryRun 只解析并返回预览，不写库也不更新抓取状态，用于 Admin 手动测试规则。
// 单个源的任何错误（含解析 panic）都只影响这个源。
func (c *Crawler) RunSource(ctx context.Context, src Source, dryRun bool) (res RunResult, err error) {
	if !c.acquire(src.ID) {
		return RunResult{}, ErrBusy
	}
	defer c.release(src.ID)

	res = RunResult{SourceID: src.ID, DryRun: dryRun}
	defer func() {
		if r := recover(); r != nil {
			c.log.Error("crawl panic", zap.Int64("source_id", src.ID), zap.Any("panic", r))
			res.Status, res.Error = RunFailed, fmt.Sprintf("parser panic: %v", r)
			err = nil
		}
		if !dryRun {
			if recErr := c.store.RecordRun(context.WithoutCancel(ctx), src.ID, res.Status, res.Error, res.Found); recErr != nil {
				c.log.Error("record crawl run failed", zap.Int64("source_id", src.ID), zap.Error(recErr))
			}
		}
	}()

	fail := func(msg string) (RunResult, error) {
		res.Status, res.Error = RunFailed, msg
		c.log.Warn("crawl failed", zap.Int64("source_id", src.ID), zap.String("url", src.URL), zap.String("error", msg))
		return res, nil
	}

	cfg, cfgErr := resolveParserConfig(src.ParserType, src.ParserConfig)
	if cfgErr != nil {
		return fail(cfgErr.Error())
	}

	doc, base, fetchErr := c.fetcher.Fetch(ctx, src.URL)
	if fetchErr != nil {
		return fail("fetch: " + fetchErr.Error())
	}

	events, skipped := ParseEvents(doc, base, src, cfg, time.Now())
	res.Found = len(events)
	if len(events) == 0 {
		return fail(fmt.Sprintf("no events parsed (skipped %d items without title or date)", skipped))
	}

	if dryRun {
		for i, e := range events {
			if i >= previewLimit {
				break
			}
			res.Preview = append(res.Preview, PreviewItem{
				Title:      e.Title,
				StartDate:  e.Schedule.Start.Format("2006-01-02"),
				EndDate:    e.Schedule.End.Format("2006-01-02"),
				StartTime:  formatMinutes(e.Schedule.StartMin),
				EndTime:    formatMinutes(e.Schedule.EndMin),
				IsAllDay:   e.Schedule.AllDay(),
				Prefecture: e.Prefecture,
				Venue:      e.Venue,
				SourceURL:  e.SourceURL,
			})
		}
		res.Status = RunSuccess
		return res, nil
	}

	created, updated, upsertErr := c.store.UpsertEvents(ctx, src.ID, events)
	if upsertErr != nil {
		return fail("store: " + upsertErr.Error())
	}
	res.Created, res.Updated = created, updated
	res.Status = RunSuccess
	if skipped > 0 {
		res.Status = RunPartial
		res.Error = fmt.Sprintf("skipped %d items without title or date", skipped)
	}
	c.log.Info("crawl finished", zap.Int64("source_id", src.ID), zap.Int("found", res.Found),
		zap.Int("created", created), zap.Int("updated", updated), zap.Int("skipped", skipped))
	return res, nil
}

// Scheduler 周期性检查到期的抓取源并依次抓取，源与源之间留出间隔，避免对目标站点造成压力。
type Scheduler struct {
	crawler *Crawler
	store   *Store
	log     *zap.Logger
	tick    time.Duration
	gap     time.Duration
}

func NewScheduler(c *Crawler, store *Store, log *zap.Logger, tick, gap time.Duration) *Scheduler {
	return &Scheduler{crawler: c, store: store, log: log, tick: tick, gap: gap}
}

func (s *Scheduler) Run(ctx context.Context) {
	s.runDue(ctx)
	ticker := time.NewTicker(s.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runDue(ctx)
		}
	}
}

func (s *Scheduler) runDue(ctx context.Context) {
	due, err := s.store.DueSources(ctx)
	if err != nil {
		s.log.Error("list due sources failed", zap.Error(err))
		return
	}
	for i, src := range due {
		if i > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(s.gap):
			}
		}
		// 单个源失败 / 超时不影响后续源
		runCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if _, err := s.crawler.RunSource(runCtx, src, false); err != nil && !errors.Is(err, ErrBusy) {
			s.log.Error("run source failed", zap.Int64("source_id", src.ID), zap.Error(err))
		}
		cancel()
	}
}
