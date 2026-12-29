-- +goose Up
-- add qbittorrent parity options to "download_clients"
ALTER TABLE `download_clients` ADD COLUMN `post_import_category` text NOT NULL DEFAULT '';
ALTER TABLE `download_clients` ADD COLUMN `initial_state` text NOT NULL DEFAULT 'started';
ALTER TABLE `download_clients` ADD COLUMN `sequential_order` bool NOT NULL DEFAULT false;
ALTER TABLE `download_clients` ADD COLUMN `first_and_last_first` bool NOT NULL DEFAULT false;
ALTER TABLE `download_clients` ADD COLUMN `content_layout` text NOT NULL DEFAULT 'default';

-- +goose Down
ALTER TABLE `download_clients` DROP COLUMN `content_layout`;
ALTER TABLE `download_clients` DROP COLUMN `first_and_last_first`;
ALTER TABLE `download_clients` DROP COLUMN `sequential_order`;
ALTER TABLE `download_clients` DROP COLUMN `initial_state`;
ALTER TABLE `download_clients` DROP COLUMN `post_import_category`;
