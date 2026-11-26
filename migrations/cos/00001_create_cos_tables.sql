-- +goose Up
-- +goose StatementBegin
CREATE TABLE crawl_sources (
  id              BIGSERIAL PRIMARY KEY,
  name            VARCHAR(120) NOT NULL,
  url             TEXT NOT NULL UNIQUE,
  default_region  VARCHAR(32),
  parser_type     VARCHAR(64) NOT NULL DEFAULT 'default',
  parser_config   JSONB NOT NULL DEFAULT '{}'::jsonb,
  enabled         BOOLEAN NOT NULL DEFAULT TRUE,
  interval_mins   INT NOT NULL DEFAULT 720 CHECK (interval_mins >= 10),
  last_run_at     TIMESTAMPTZ,
  last_status     VARCHAR(32),
  last_error      TEXT,
  last_event_count INT NOT NULL DEFAULT 0,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE events (
  id              BIGSERIAL PRIMARY KEY,
  dedup_key       VARCHAR(128) NOT NULL UNIQUE,
  title           VARCHAR(255) NOT NULL,
  start_date      DATE NOT NULL,
  end_date        DATE NOT NULL,
  start_time      TIME,
  end_time        TIME,
  is_all_day      BOOLEAN NOT NULL DEFAULT TRUE,
  timezone        VARCHAR(64) NOT NULL DEFAULT 'Asia/Tokyo',
  region          VARCHAR(32),
  prefecture      VARCHAR(32),
  venue           VARCHAR(255),
  source_url      TEXT,
  origin_type     VARCHAR(32) NOT NULL,
  source_id       BIGINT REFERENCES crawl_sources(id) ON DELETE SET NULL,
  status          VARCHAR(32) NOT NULL DEFAULT 'published',
  created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT events_date_order CHECK (end_date >= start_date)
);

CREATE INDEX idx_events_dates ON events (start_date, end_date);
CREATE INDEX idx_events_prefecture ON events (prefecture);
CREATE INDEX idx_events_region ON events (region);
CREATE INDEX idx_events_status ON events (status);
CREATE INDEX idx_events_source ON events (source_id);

CREATE TABLE url_requests (
  id              BIGSERIAL PRIMARY KEY,
  url             TEXT NOT NULL,
  suggested_name  VARCHAR(120),
  note            TEXT,
  submitted_by    VARCHAR(128),
  status          VARCHAR(32) NOT NULL DEFAULT 'pending',
  created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  reviewed_at     TIMESTAMPTZ
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS url_requests;
DROP TABLE IF EXISTS events;
DROP TABLE IF EXISTS crawl_sources;
-- +goose StatementEnd
