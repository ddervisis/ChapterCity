-- +goose Up
ALTER TABLE `indexers` ADD COLUMN `definition_id` text NOT NULL DEFAULT '';
ALTER TABLE `app_settings` ADD COLUMN `source_manifest_url` text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE `app_settings` DROP COLUMN `source_manifest_url`;
ALTER TABLE `indexers` DROP COLUMN `definition_id`;
