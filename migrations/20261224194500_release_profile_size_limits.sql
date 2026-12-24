-- +goose Up
ALTER TABLE `release_profiles` ADD COLUMN `min_size_mb` integer NOT NULL DEFAULT 0;
ALTER TABLE `release_profiles` ADD COLUMN `max_size_mb` integer NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE `release_profiles` DROP COLUMN `max_size_mb`;
ALTER TABLE `release_profiles` DROP COLUMN `min_size_mb`;
