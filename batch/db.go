package main

import (
	"database/sql"
	"fmt"
	"log"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

var jst = time.FixedZone("Asia/Tokyo", 9*60*60)

type DB struct {
	conn *sql.DB
}

func ConnectDB(dsn string) (*DB, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	
	for i := 0; i < 5; i++ {
		err = db.Ping()
		if err == nil {
			break
		}
		log.Printf("DB connection failed, retrying... (%d/5)", i+1)
		time.Sleep(5 * time.Second)
	}
	
	if err != nil {
		return nil, fmt.Errorf("could not connect to DB: %v", err)
	}

	return &DB{conn: db}, nil
}

func (db *DB) Close() {
	db.conn.Close()
}

const (
	upsertHourlySQL = `
		INSERT INTO energy_data
			(date, hour, gen_1, gen_2, gen_total, consumption, selling, buying, is_failed, error_message, fetched_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, FALSE, NULL, ?)
		ON DUPLICATE KEY UPDATE
			gen_1 = VALUES(gen_1),
			gen_2 = VALUES(gen_2),
			gen_total = VALUES(gen_total),
			consumption = VALUES(consumption),
			selling = VALUES(selling),
			buying = VALUES(buying),
			error_message = IF(is_failed, 'recovered', error_message),
			retried_at = IF(is_failed, VALUES(fetched_at), retried_at),
			is_failed = FALSE,
			fetched_at = VALUES(fetched_at)`

	upsertFailedSQL = `
		INSERT INTO energy_data
			(date, hour, gen_1, gen_2, gen_total, consumption, selling, buying, is_failed, error_message, fetched_at)
		VALUES (?, ?, 0, 0, 0, 0, 0, 0, TRUE, ?, ?)
		ON DUPLICATE KEY UPDATE
			error_message = IF(is_failed, VALUES(error_message), error_message),
			fetched_at = IF(is_failed, VALUES(fetched_at), fetched_at)`

	createSystemStateTableSQL = `
		CREATE TABLE IF NOT EXISTS system_state (
			state_key VARCHAR(64) NOT NULL,
			state_value VARCHAR(255) NOT NULL,
			updated_at DATETIME NOT NULL COMMENT '更新日時 (JST)',
			PRIMARY KEY (state_key)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`

	upsertSystemStateSQL = `
		INSERT INTO system_state (state_key, state_value, updated_at)
		VALUES (?, ?, ?)
		ON DUPLICATE KEY UPDATE
			state_value = VALUES(state_value),
			updated_at = VALUES(updated_at)`

	stateKeyOmronLastIP  = "omron_last_ip"
	stateKeyOmronLastMAC = "omron_last_mac"
)

// EnsureSystemStateTable は system_state テーブルが存在しない場合に作成する
func (db *DB) EnsureSystemStateTable() error {
	_, err := db.conn.Exec(createSystemStateTableSQL)
	return err
}

// GetSystemState は system_state テーブルから指定キーの値を取得する（未登録時は空文字を返す）
func (db *DB) GetSystemState(key string) (string, error) {
	var value string
	err := db.conn.QueryRow("SELECT state_value FROM system_state WHERE state_key = ?", key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return value, nil
}

// SetSystemState は system_state テーブルに指定キーの値を保存または更新する
func (db *DB) SetSystemState(key, value string) error {
	now := time.Now().In(jst)
	_, err := db.conn.Exec(upsertSystemStateSQL, key, value, now)
	return err
}

// SaveHourlyData は 1時間分のデータを保存または更新する
func (db *DB) SaveHourlyData(date string, record HourlyRecord) error {
	now := time.Now().In(jst)
	_, err := db.conn.Exec(upsertHourlySQL, date, record.Hour, record.Gen1, record.Gen2, record.GenTotal, record.Consumption, record.Selling, record.Buying, now)
	return err
}

// SaveDailyData は 1日分のデータを単一トランザクションで保存または更新する
func (db *DB) SaveDailyData(date string, records []HourlyRecord) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(upsertHourlySQL)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().In(jst)
	for _, record := range records {
		if _, err := stmt.Exec(date, record.Hour, record.Gen1, record.Gen2, record.GenTotal, record.Consumption, record.Selling, record.Buying, now); err != nil {
			return fmt.Errorf("failed to save hour %02d: %w", record.Hour, err)
		}
	}

	return tx.Commit()
}

// SaveFailedRecord は取得に失敗した際に、値を 0 として保存する（既存の正常データは上書きしない）
func (db *DB) SaveFailedRecord(date string, hour int, errMsg string) error {
	now := time.Now().In(jst)
	_, err := db.conn.Exec(upsertFailedSQL, date, hour, errMsg, now)
	return err
}

// SaveDailyFailedRecords は 1日分（0〜23時）の失敗レコードを単一トランザクションで保存する
func (db *DB) SaveDailyFailedRecords(date string, errMsg string) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(upsertFailedSQL)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().In(jst)
	for h := 0; h < 24; h++ {
		if _, err := stmt.Exec(date, h, errMsg, now); err != nil {
			return fmt.Errorf("failed to save failed record for hour %02d: %w", h, err)
		}
	}

	return tx.Commit()
}

// GetFailedDates は取得に失敗している（is_failed=true）日付の一覧を YYYYMMDD 形式で取得する
func (db *DB) GetFailedDates() ([]string, error) {
	rows, err := db.conn.Query("SELECT DISTINCT DATE_FORMAT(date, '%Y%m%d') FROM energy_data WHERE is_failed = TRUE ORDER BY date ASC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var dates []string
	for rows.Next() {
		var date string
		if err := rows.Scan(&date); err != nil {
			return nil, err
		}
		dates = append(dates, date)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return dates, nil
}

// IsDateFetched は、その日の全データ（24時間分）が正常に取得できているか確認する
func (db *DB) IsDateFetched(date string) (bool, error) {
	var count int
	err := db.conn.QueryRow("SELECT COUNT(*) FROM energy_data WHERE date = ? AND is_failed = FALSE", date).Scan(&count)
	if err != nil {
		return false, err
	}
	return count >= 24, nil
}
