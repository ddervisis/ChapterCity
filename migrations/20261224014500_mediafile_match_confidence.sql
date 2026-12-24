-- +goose Up
-- add "match_confidence" and "match_source" columns to "media_files" table
ALTER TABLE `media_files` ADD COLUMN `match_confidence` integer NOT NULL DEFAULT 0;
ALTER TABLE `media_files` ADD COLUMN `match_source` text NOT NULL DEFAULT 'unmatched';

-- +goose Down
-- reverse: add "match_confidence" and "match_source" columns to "media_files" table
ALTER TABLE `media_files` DROP COLUMN `match_source`;
ALTER TABLE `media_files` DROP COLUMN `match_confidence`;
