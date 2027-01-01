-- +goose Up
-- add global and per-series hide_decimal_chapters option
ALTER TABLE `app_settings` ADD COLUMN `hide_decimal_chapters` bool NOT NULL DEFAULT false;
ALTER TABLE `series` ADD COLUMN `hide_decimal_chapters` bool NULL;

-- +goose Down
ALTER TABLE `series` DROP COLUMN `hide_decimal_chapters`;
ALTER TABLE `app_settings` DROP COLUMN `hide_decimal_chapters`;
