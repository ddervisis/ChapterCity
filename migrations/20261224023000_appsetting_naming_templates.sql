-- +goose Up
ALTER TABLE `app_settings` ADD COLUMN `default_chapter_template` text NOT NULL DEFAULT '{Series Title}/Vol.{Volume:00} Ch.{Chapter:000} - {Chapter Title} [{Group}].cbz';
ALTER TABLE `app_settings` ADD COLUMN `default_volume_template` text NOT NULL DEFAULT '{Series Title}/{Series Title} - Vol.{Volume:00} [{Group}].cbz';

-- +goose Down
ALTER TABLE `app_settings` DROP COLUMN `default_volume_template`;
ALTER TABLE `app_settings` DROP COLUMN `default_chapter_template`;
