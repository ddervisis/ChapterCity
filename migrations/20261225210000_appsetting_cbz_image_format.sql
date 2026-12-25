-- +goose Up
ALTER TABLE `app_settings` ADD COLUMN `cbz_image_format` text NOT NULL DEFAULT 'original';
ALTER TABLE `app_settings` ADD COLUMN `cbz_image_quality` integer NOT NULL DEFAULT 85;

-- +goose Down
ALTER TABLE `app_settings` DROP COLUMN `cbz_image_quality`;
ALTER TABLE `app_settings` DROP COLUMN `cbz_image_format`;
