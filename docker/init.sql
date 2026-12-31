-- 太陽光発電送信ユニットから取得した生データを保存する
CREATE TABLE IF NOT EXISTS energy_data (
    date DATE NOT NULL,
    hour TINYINT UNSIGNED NOT NULL CHECK (hour BETWEEN 0 AND 23),
    measured_at DATETIME AS (DATE_ADD(CAST(date AS DATETIME), INTERVAL hour HOUR)) STORED COMMENT '計測日時 (Grafana時系列クエリ用)',
    gen_1 INT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'パワーコントローラ1発電量 (Wh)',
    gen_2 INT UNSIGNED NOT NULL DEFAULT 0 COMMENT 'パワーコントローラ2発電量 (Wh)',
    gen_3 INT UNSIGNED DEFAULT NULL COMMENT '将来用3 (Wh)',
    gen_4 INT UNSIGNED DEFAULT NULL COMMENT '将来用4 (Wh)',
    gen_5 INT UNSIGNED DEFAULT NULL COMMENT '将来用5 (Wh)',
    gen_total INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '1-5の合計発電量 (Wh)',
    consumption INT NOT NULL DEFAULT 0 COMMENT '消費電力量 (Wh)',
    selling INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '売電量 (Wh)',
    buying INT UNSIGNED NOT NULL DEFAULT 0 COMMENT '買電量 (Wh)',
    is_failed BOOLEAN NOT NULL DEFAULT FALSE COMMENT '取得失敗フラグ',
    error_message TEXT DEFAULT NULL COMMENT 'エラー内容',
    fetched_at DATETIME NOT NULL COMMENT '保存日時 (JST)',
    retried_at DATETIME DEFAULT NULL COMMENT '再取得成功日時 (JST)',
    corrected_at DATETIME DEFAULT NULL COMMENT '手動補正日時 (JST)',
    PRIMARY KEY (date, hour),
    INDEX idx_measured_at (measured_at),
    INDEX idx_is_failed_date (is_failed, date)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- 自動探索で特定した計測ユニットの接続先キャッシュ等のシステム状態を保持する
CREATE TABLE IF NOT EXISTS system_state (
    state_key VARCHAR(64) NOT NULL,
    state_value VARCHAR(255) NOT NULL,
    updated_at DATETIME NOT NULL COMMENT '更新日時 (JST)',
    PRIMARY KEY (state_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
