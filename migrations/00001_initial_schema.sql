-- +goose Up
-- Baseline Chapter City SQLite schema (all Ent entities + FTS5 full-text search virtual table & triggers).

-- create "app_settings" table
CREATE TABLE `app_settings` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `singleton_key` text NOT NULL,
  `auth_username` text NOT NULL DEFAULT '',
  `auth_password_hash` text NOT NULL DEFAULT '',
  `nsfw_enabled` bool NOT NULL DEFAULT false,
  `flaresolverr_url` text NOT NULL DEFAULT 'http://flaresolverr:8191/v1',
  `browser_cdp_url` text NOT NULL DEFAULT 'http://browser:9222',
  `source_manifest_url` text NOT NULL DEFAULT '',
  `recycle_bin_path` text NOT NULL DEFAULT '',
  `recycle_bin_cleanup_days` integer NOT NULL DEFAULT 7,
  `use_hardlinks` bool NOT NULL DEFAULT true,
  `default_chapter_template` text NOT NULL DEFAULT '{Series Title}/Vol.{Volume:00} Ch.{Chapter:000} - {Chapter Title} [{Group}].cbz',
  `default_volume_template` text NOT NULL DEFAULT '{Series Title}/{Series Title} - Vol.{Volume:00} [{Group}].cbz',
  `cbz_image_format` text NOT NULL DEFAULT 'original',
  `cbz_image_quality` integer NOT NULL DEFAULT 85,
  `backup_retention_count` integer NOT NULL DEFAULT 10,
  PRIMARY KEY (`id`)
);
CREATE UNIQUE INDEX `app_settings_singleton_key_key` ON `app_settings` (`singleton_key`);

-- create "user_sessions" table
CREATE TABLE `user_sessions` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `token_hash` text NOT NULL,
  `username` text NOT NULL,
  `user_agent` text NOT NULL DEFAULT '',
  `expires_at` datetime NOT NULL,
  PRIMARY KEY (`id`)
);
CREATE UNIQUE INDEX `user_sessions_token_hash_key` ON `user_sessions` (`token_hash`);
CREATE INDEX `usersession_expires_at` ON `user_sessions` (`expires_at`);

-- create "quality_profiles" table
CREATE TABLE `quality_profiles` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `upgrade_allowed` bool NOT NULL DEFAULT true,
  `upgrade_volume_over_chapters` bool NOT NULL DEFAULT true,
  `cutoff_tier` text NOT NULL DEFAULT 'official_digital_volume',
  `tier_order_json` json NOT NULL,
  PRIMARY KEY (`id`)
);
CREATE UNIQUE INDEX `quality_profiles_name_key` ON `quality_profiles` (`name`);

-- create "release_profiles" table
CREATE TABLE `release_profiles` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `preferred_languages_json` json NOT NULL,
  `preferred_groups_json` json NOT NULL,
  `ignored_groups_json` json NOT NULL,
  `must_contain_json` json NOT NULL,
  `must_not_contain_json` json NOT NULL,
  `prefer_protocol` text NOT NULL DEFAULT 'any',
  `min_size_mb` integer NOT NULL DEFAULT 0,
  `max_size_mb` integer NOT NULL DEFAULT 0,
  PRIMARY KEY (`id`)
);
CREATE UNIQUE INDEX `release_profiles_name_key` ON `release_profiles` (`name`);

-- create "libraries" table
CREATE TABLE `libraries` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `root_path` text NOT NULL,
  `write_sidecar_metadata` bool NOT NULL DEFAULT false,
  `default_quality_profile_id` uuid NOT NULL,
  `default_release_profile_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `libraries_release_profiles_default_libraries` FOREIGN KEY (`default_release_profile_id`) REFERENCES `release_profiles` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `libraries_quality_profiles_default_libraries` FOREIGN KEY (`default_quality_profile_id`) REFERENCES `quality_profiles` (`id`) ON UPDATE NO ACTION ON DELETE NO ACTION
);
CREATE UNIQUE INDEX `libraries_name_key` ON `libraries` (`name`);
CREATE UNIQUE INDEX `libraries_root_path_key` ON `libraries` (`root_path`);

-- create "series" table
CREATE TABLE `series` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `slug` text NOT NULL,
  `folder_name` text NOT NULL,
  `title_canonical` text NOT NULL,
  `title_canonical_locked` bool NOT NULL DEFAULT false,
  `title_romaji` text NOT NULL DEFAULT '',
  `title_native` text NOT NULL DEFAULT '',
  `anilist_id` integer NULL,
  `mangadex_id` text NULL,
  `mangaupdates_id` integer NULL,
  `mal_id` integer NULL,
  `media_type` text NOT NULL DEFAULT 'manga',
  `reading_mode` text NOT NULL DEFAULT 'rtl',
  `publication_status` text NOT NULL DEFAULT 'releasing',
  `is_adult` bool NOT NULL DEFAULT false,
  `monitored` bool NOT NULL DEFAULT true,
  `monitor_new_chapters` bool NOT NULL DEFAULT true,
  `synopsis_html` text NOT NULL DEFAULT '',
  `cover_key` text NOT NULL DEFAULT '',
  `cover_source_url` text NOT NULL DEFAULT '',
  `start_year` integer NULL,
  `start_date` text NOT NULL DEFAULT '',
  `genres_json` json NOT NULL,
  `extra_meta_json` json NOT NULL,
  `last_metadata_sync_at` datetime NULL,
  `last_disk_scan_at` datetime NULL,
  `library_id` uuid NOT NULL,
  `quality_profile_id` uuid NOT NULL,
  `release_profile_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `series_release_profiles_series` FOREIGN KEY (`release_profile_id`) REFERENCES `release_profiles` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `series_quality_profiles_series` FOREIGN KEY (`quality_profile_id`) REFERENCES `quality_profiles` (`id`) ON UPDATE NO ACTION ON DELETE NO ACTION,
  CONSTRAINT `series_libraries_series` FOREIGN KEY (`library_id`) REFERENCES `libraries` (`id`) ON UPDATE NO ACTION ON DELETE NO ACTION
);
CREATE UNIQUE INDEX `series_slug_key` ON `series` (`slug`);
CREATE UNIQUE INDEX `series_anilist_id_key` ON `series` (`anilist_id`);
CREATE UNIQUE INDEX `series_mangadex_id_key` ON `series` (`mangadex_id`);
CREATE UNIQUE INDEX `series_mangaupdates_id_key` ON `series` (`mangaupdates_id`);
CREATE UNIQUE INDEX `series_mal_id_key` ON `series` (`mal_id`);
CREATE INDEX `series_library_id` ON `series` (`library_id`);
CREATE UNIQUE INDEX `series_library_id_folder_name` ON `series` (`library_id`, `folder_name`);
CREATE INDEX `series_monitored` ON `series` (`monitored`);
CREATE INDEX `series_publication_status` ON `series` (`publication_status`);

-- create "series_alias" table
CREATE TABLE `series_alias` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `alias` text NOT NULL,
  `alias_normalized` text NOT NULL,
  `source` text NOT NULL DEFAULT 'anilist',
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `series_alias_series_aliases` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
CREATE UNIQUE INDEX `seriesalias_series_id_alias_normalized` ON `series_alias` (`series_id`, `alias_normalized`);
CREATE INDEX `seriesalias_alias_normalized` ON `series_alias` (`alias_normalized`);

-- create "volumes" table
CREATE TABLE `volumes` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `volume_number` real NOT NULL,
  `volume_display` text NOT NULL,
  `title` text NOT NULL DEFAULT '',
  `monitored` bool NOT NULL DEFAULT true,
  `release_date` datetime NULL,
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `volumes_series_volumes` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
CREATE UNIQUE INDEX `volume_series_id_volume_number` ON `volumes` (`series_id`, `volume_number`);

-- create "media_files" table
CREATE TABLE `media_files` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `relative_path` text NOT NULL,
  `file_format` text NOT NULL DEFAULT 'cbz',
  `size_bytes` integer NOT NULL DEFAULT 0,
  `page_count` integer NOT NULL DEFAULT 0,
  `quality_tier` text NOT NULL DEFAULT 'direct_web_chapter',
  `language_code` text NOT NULL DEFAULT 'en',
  `scanlator_group` text NOT NULL DEFAULT '',
  `is_volume_pack` bool NOT NULL DEFAULT false,
  `volume_number` real NULL,
  `chapter_start` real NULL,
  `chapter_end` real NULL,
  `release_title` text NOT NULL DEFAULT '',
  `match_confidence` integer NOT NULL DEFAULT 0,
  `match_source` text NOT NULL DEFAULT 'unmatched',
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `media_files_series_media_files` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
CREATE UNIQUE INDEX `mediafile_series_id_relative_path` ON `media_files` (`series_id`, `relative_path`);

-- create "chapters" table
CREATE TABLE `chapters` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `chapter_kind` text NOT NULL DEFAULT 'main',
  `number_numeric` real NOT NULL,
  `number_display` text NOT NULL,
  `title` text NOT NULL DEFAULT '',
  `monitored` bool NOT NULL DEFAULT true,
  `released_at` datetime NULL,
  `metadata_source` text NOT NULL DEFAULT 'mangadex',
  `media_file_id` uuid NULL,
  `series_id` uuid NOT NULL,
  `volume_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `chapters_volumes_chapters` FOREIGN KEY (`volume_id`) REFERENCES `volumes` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `chapters_series_chapters` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `chapters_media_files_chapters` FOREIGN KEY (`media_file_id`) REFERENCES `media_files` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL
);
CREATE UNIQUE INDEX `chapter_series_id_chapter_kind_number_numeric` ON `chapters` (`series_id`, `chapter_kind`, `number_numeric`);
CREATE INDEX `chapter_series_id_monitored` ON `chapters` (`series_id`, `monitored`);
CREATE INDEX `chapter_volume_id` ON `chapters` (`volume_id`);
CREATE INDEX `chapter_media_file_id` ON `chapters` (`media_file_id`);

-- create "indexers" table
CREATE TABLE `indexers` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `kind` text NOT NULL,
  `definition_id` text NOT NULL DEFAULT '',
  `enabled` bool NOT NULL DEFAULT true,
  `enable_rss` bool NOT NULL DEFAULT true,
  `enable_interactive_search` bool NOT NULL DEFAULT true,
  `enable_auto_search` bool NOT NULL DEFAULT true,
  `base_url` text NOT NULL DEFAULT '',
  `api_key_enc` text NOT NULL DEFAULT '',
  `categories_json` json NOT NULL,
  `rate_limit_rpm` integer NOT NULL DEFAULT 30,
  `priority` integer NOT NULL DEFAULT 25,
  `use_flaresolverr` bool NOT NULL DEFAULT false,
  `last_error` text NOT NULL DEFAULT '',
  `last_checked_at` datetime NULL,
  PRIMARY KEY (`id`)
);
CREATE UNIQUE INDEX `indexers_name_key` ON `indexers` (`name`);

-- create "download_clients" table
CREATE TABLE `download_clients` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `kind` text NOT NULL,
  `enabled` bool NOT NULL DEFAULT true,
  `priority` integer NOT NULL DEFAULT 1,
  `host` text NOT NULL DEFAULT '',
  `port` integer NOT NULL DEFAULT 0,
  `use_ssl` bool NOT NULL DEFAULT false,
  `url_base` text NOT NULL DEFAULT '',
  `username` text NOT NULL DEFAULT '',
  `password_enc` text NOT NULL DEFAULT '',
  `api_key_enc` text NOT NULL DEFAULT '',
  `category` text NOT NULL DEFAULT 'chaptercity',
  `remote_path_mapping_from` text NOT NULL DEFAULT '',
  `remote_path_mapping_to` text NOT NULL DEFAULT '',
  `max_concurrent_downloads` integer NOT NULL DEFAULT 2,
  `page_delay_ms` integer NOT NULL DEFAULT 400,
  PRIMARY KEY (`id`)
);
CREATE UNIQUE INDEX `download_clients_name_key` ON `download_clients` (`name`);

-- create "tracked_downloads" table
CREATE TABLE `tracked_downloads` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `external_id` text NOT NULL,
  `release_title` text NOT NULL,
  `protocol` text NOT NULL,
  `quality_tier` text NOT NULL DEFAULT 'direct_web_chapter',
  `language_code` text NOT NULL DEFAULT 'en',
  `scanlator_group` text NOT NULL DEFAULT '',
  `source_url` text NOT NULL DEFAULT '',
  `state` text NOT NULL DEFAULT 'queued',
  `progress_pct` real NOT NULL DEFAULT 0,
  `pages_done` integer NOT NULL DEFAULT 0,
  `pages_total` integer NOT NULL DEFAULT 0,
  `size_bytes` integer NOT NULL DEFAULT 0,
  `output_path` text NOT NULL DEFAULT '',
  `status_message` text NOT NULL DEFAULT '',
  `grabbed_at` datetime NOT NULL,
  `chapter_id` uuid NULL,
  `download_client_id` uuid NOT NULL,
  `indexer_id` uuid NULL,
  `series_id` uuid NOT NULL,
  `volume_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `tracked_downloads_volumes_tracked_downloads` FOREIGN KEY (`volume_id`) REFERENCES `volumes` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `tracked_downloads_series_tracked_downloads` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `tracked_downloads_indexers_tracked_downloads` FOREIGN KEY (`indexer_id`) REFERENCES `indexers` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `tracked_downloads_download_clients_tracked_downloads` FOREIGN KEY (`download_client_id`) REFERENCES `download_clients` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `tracked_downloads_chapters_tracked_downloads` FOREIGN KEY (`chapter_id`) REFERENCES `chapters` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL
);
CREATE UNIQUE INDEX `trackeddownload_download_client_id_external_id` ON `tracked_downloads` (`download_client_id`, `external_id`);
CREATE INDEX `trackeddownload_state` ON `tracked_downloads` (`state`);
CREATE INDEX `trackeddownload_series_id` ON `tracked_downloads` (`series_id`);

-- create "history_events" table
CREATE TABLE `history_events` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `event_type` text NOT NULL,
  `release_title` text NOT NULL DEFAULT '',
  `source_name` text NOT NULL DEFAULT '',
  `quality_tier` text NOT NULL DEFAULT '',
  `language_code` text NOT NULL DEFAULT 'en',
  `details_json` json NULL,
  `occurred_at` datetime NOT NULL,
  `chapter_id` uuid NULL,
  `series_id` uuid NOT NULL,
  `volume_id` uuid NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `history_events_volumes_history_events` FOREIGN KEY (`volume_id`) REFERENCES `volumes` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL,
  CONSTRAINT `history_events_series_history_events` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE,
  CONSTRAINT `history_events_chapters_history_events` FOREIGN KEY (`chapter_id`) REFERENCES `chapters` (`id`) ON UPDATE NO ACTION ON DELETE SET NULL
);
CREATE INDEX `historyevent_series_id_occurred_at` ON `history_events` (`series_id`, `occurred_at`);
CREATE INDEX `historyevent_event_type` ON `history_events` (`event_type`);

-- create "blocklist_items" table
CREATE TABLE `blocklist_items` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `release_title` text NOT NULL,
  `indexer_name` text NOT NULL DEFAULT '',
  `protocol` text NOT NULL,
  `source_url` text NOT NULL DEFAULT '',
  `reason` text NOT NULL DEFAULT '',
  `blocked_at` datetime NOT NULL,
  `series_id` uuid NOT NULL,
  PRIMARY KEY (`id`),
  CONSTRAINT `blocklist_items_series_blocklist_items` FOREIGN KEY (`series_id`) REFERENCES `series` (`id`) ON UPDATE NO ACTION ON DELETE CASCADE
);
CREATE INDEX `blocklistitem_series_id_release_title` ON `blocklist_items` (`series_id`, `release_title`);

-- create "commands" table
CREATE TABLE `commands` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `lane` text NOT NULL,
  `dedup_key` text NOT NULL DEFAULT '',
  `body_json` json NULL,
  `status` text NOT NULL DEFAULT 'queued',
  `message` text NOT NULL DEFAULT '',
  `started_at` datetime NULL,
  `ended_at` datetime NULL,
  PRIMARY KEY (`id`)
);
CREATE INDEX `command_status_lane` ON `commands` (`status`, `lane`);
CREATE INDEX `command_dedup_key` ON `commands` (`dedup_key`);

-- create "scheduled_tasks" table
CREATE TABLE `scheduled_tasks` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `interval_minutes` integer NOT NULL,
  `last_execution_at` datetime NULL,
  `last_duration_ms` integer NOT NULL DEFAULT 0,
  `next_execution_at` datetime NULL,
  PRIMARY KEY (`id`)
);
CREATE UNIQUE INDEX `scheduled_tasks_name_key` ON `scheduled_tasks` (`name`);

-- create "connections" table
CREATE TABLE `connections` (
  `id` uuid NOT NULL,
  `created_at` datetime NOT NULL,
  `updated_at` datetime NOT NULL,
  `name` text NOT NULL,
  `kind` text NOT NULL,
  `enabled` bool NOT NULL DEFAULT true,
  `on_grab` bool NOT NULL DEFAULT false,
  `on_import` bool NOT NULL DEFAULT true,
  `on_upgrade` bool NOT NULL DEFAULT true,
  `on_health_issue` bool NOT NULL DEFAULT false,
  `config_json` json NULL,
  `secrets_enc` text NOT NULL DEFAULT '',
  PRIMARY KEY (`id`)
);
CREATE UNIQUE INDEX `connections_name_key` ON `connections` (`name`);

-- SQLite FTS5 virtual table mirroring series titles and concatenated series_alias entries.
CREATE VIRTUAL TABLE `series_fts` USING fts5(
  `series_id` UNINDEXED,
  `title_canonical`,
  `title_romaji`,
  `title_native`,
  `aliases`,
  tokenize = 'unicode61 remove_diacritics 2'
);

-- +goose StatementBegin
CREATE TRIGGER `series_fts_ai` AFTER INSERT ON `series` BEGIN
  INSERT INTO `series_fts` (`series_id`, `title_canonical`, `title_romaji`, `title_native`, `aliases`)
  VALUES (
    NEW.`id`,
    NEW.`title_canonical`,
    NEW.`title_romaji`,
    NEW.`title_native`,
    COALESCE((SELECT group_concat(`alias`, ' ') FROM `series_alias` WHERE `series_id` = NEW.`id`), '')
  );
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER `series_fts_au` AFTER UPDATE OF `title_canonical`, `title_romaji`, `title_native` ON `series` BEGIN
  DELETE FROM `series_fts` WHERE `series_id` = OLD.`id`;
  INSERT INTO `series_fts` (`series_id`, `title_canonical`, `title_romaji`, `title_native`, `aliases`)
  VALUES (
    NEW.`id`,
    NEW.`title_canonical`,
    NEW.`title_romaji`,
    NEW.`title_native`,
    COALESCE((SELECT group_concat(`alias`, ' ') FROM `series_alias` WHERE `series_id` = NEW.`id`), '')
  );
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER `series_fts_ad` AFTER DELETE ON `series` BEGIN
  DELETE FROM `series_fts` WHERE `series_id` = OLD.`id`;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER `series_alias_fts_ai` AFTER INSERT ON `series_alias` BEGIN
  DELETE FROM `series_fts` WHERE `series_id` = NEW.`series_id`;
  INSERT INTO `series_fts` (`series_id`, `title_canonical`, `title_romaji`, `title_native`, `aliases`)
  SELECT
    s.`id`,
    s.`title_canonical`,
    s.`title_romaji`,
    s.`title_native`,
    COALESCE((SELECT group_concat(`alias`, ' ') FROM `series_alias` WHERE `series_id` = s.`id`), '')
  FROM `series` s
  WHERE s.`id` = NEW.`series_id`;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER `series_alias_fts_au` AFTER UPDATE OF `alias` ON `series_alias` BEGIN
  DELETE FROM `series_fts` WHERE `series_id` = NEW.`series_id`;
  INSERT INTO `series_fts` (`series_id`, `title_canonical`, `title_romaji`, `title_native`, `aliases`)
  SELECT
    s.`id`,
    s.`title_canonical`,
    s.`title_romaji`,
    s.`title_native`,
    COALESCE((SELECT group_concat(`alias`, ' ') FROM `series_alias` WHERE `series_id` = s.`id`), '')
  FROM `series` s
  WHERE s.`id` = NEW.`series_id`;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER `series_alias_fts_ad` AFTER DELETE ON `series_alias` BEGIN
  DELETE FROM `series_fts` WHERE `series_id` = OLD.`series_id`;
  INSERT INTO `series_fts` (`series_id`, `title_canonical`, `title_romaji`, `title_native`, `aliases`)
  SELECT
    s.`id`,
    s.`title_canonical`,
    s.`title_romaji`,
    s.`title_native`,
    COALESCE((SELECT group_concat(`alias`, ' ') FROM `series_alias` WHERE `series_id` = s.`id`), '')
  FROM `series` s
  WHERE s.`id` = OLD.`series_id`;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS `series_alias_fts_ad`;
DROP TRIGGER IF EXISTS `series_alias_fts_au`;
DROP TRIGGER IF EXISTS `series_alias_fts_ai`;
DROP TRIGGER IF EXISTS `series_fts_ad`;
DROP TRIGGER IF EXISTS `series_fts_au`;
DROP TRIGGER IF EXISTS `series_fts_ai`;
DROP TABLE IF EXISTS `series_fts`;
DROP TABLE IF EXISTS `connections`;
DROP TABLE IF EXISTS `scheduled_tasks`;
DROP TABLE IF EXISTS `commands`;
DROP TABLE IF EXISTS `blocklist_items`;
DROP TABLE IF EXISTS `history_events`;
DROP TABLE IF EXISTS `tracked_downloads`;
DROP TABLE IF EXISTS `download_clients`;
DROP TABLE IF EXISTS `indexers`;
DROP TABLE IF EXISTS `chapters`;
DROP TABLE IF EXISTS `media_files`;
DROP TABLE IF EXISTS `volumes`;
DROP TABLE IF EXISTS `series_alias`;
DROP TABLE IF EXISTS `series`;
DROP TABLE IF EXISTS `libraries`;
DROP TABLE IF EXISTS `release_profiles`;
DROP TABLE IF EXISTS `quality_profiles`;
DROP TABLE IF EXISTS `user_sessions`;
DROP TABLE IF EXISTS `app_settings`;
