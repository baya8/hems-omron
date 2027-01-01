-- 自動探索で特定した計測ユニットの接続先キャッシュ等のシステム状態を保持する
CREATE TABLE IF NOT EXISTS system_state (
    state_key VARCHAR(64) NOT NULL,
    state_value VARCHAR(255) NOT NULL,
    updated_at DATETIME NOT NULL COMMENT '更新日時 (JST)',
    PRIMARY KEY (state_key)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
