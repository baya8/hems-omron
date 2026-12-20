-- 既存の energy_data テーブルに改善案 A を適用するためのマイグレーション SQL
-- 適用前にバックアップを取得し、負値や不正な hour が存在しないことを確認してください。

ALTER TABLE energy_data
    MODIFY COLUMN hour TINYINT UNSIGNED NOT NULL,
    MODIFY COLUMN gen_1 INT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'パワーコントローラ1発電量 (Wh)',
    MODIFY COLUMN gen_2 INT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'パワーコントローラ2発電量 (Wh)',
    MODIFY COLUMN gen_3 INT UNSIGNED DEFAULT NULL COMMENT '将来用3 (Wh)',
    MODIFY COLUMN gen_4 INT UNSIGNED DEFAULT NULL COMMENT '将来用4 (Wh)',
    MODIFY COLUMN gen_5 INT UNSIGNED DEFAULT NULL COMMENT '将来用5 (Wh)',
    MODIFY COLUMN gen_total INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '1-5の合計発電量 (Wh)',
    MODIFY COLUMN consumption INT NOT NULL DEFAULT 0 COMMENT '消費電力量 (Wh)',
    MODIFY COLUMN selling INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '売電量 (Wh)',
    MODIFY COLUMN buying INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '買電量 (Wh)',
    MODIFY COLUMN fetched_at DATETIME NOT NULL COMMENT '保存日時 (JST)',
    MODIFY COLUMN retried_at DATETIME DEFAULT NULL COMMENT '再取得成功日時 (JST)',
    MODIFY COLUMN corrected_at DATETIME DEFAULT NULL COMMENT '手動補正日時 (JST)',
    ADD CONSTRAINT chk_energy_data_hour CHECK (hour BETWEEN 0 AND 23),
    ADD COLUMN measured_at DATETIME AS (DATE_ADD(CAST(date AS DATETIME), INTERVAL hour HOUR)) STORED COMMENT '計測日時 (Grafana時系列クエリ用)' AFTER hour,
    ADD INDEX idx_measured_at (measured_at),
    ADD INDEX idx_is_failed_date (is_failed, date),
    ENGINE=InnoDB,
    CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;

-- 既存の未使用カラム (gen_3〜gen_5) の初期値 0 を NULL に統一する
UPDATE energy_data
SET gen_3 = NULL, gen_4 = NULL, gen_5 = NULL
WHERE gen_3 = 0 AND gen_4 = 0 AND gen_5 = 0;
