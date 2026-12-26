-- +goose Up
ALTER TABLE `app_settings` ADD COLUMN `browser_cdp_url` text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE `app_settings` DROP COLUMN `browser_cdp_url`;
