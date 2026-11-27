-- +goose Up
-- 管理员手动编辑过的事件置为 true；抓取任务不再覆盖这些行。
ALTER TABLE events ADD COLUMN manual_override BOOLEAN NOT NULL DEFAULT FALSE;

-- +goose Down
ALTER TABLE events DROP COLUMN manual_override;
