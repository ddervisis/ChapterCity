-- +goose Up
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
