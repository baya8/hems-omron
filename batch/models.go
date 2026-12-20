package main

import (
	"database/sql"
	"time"
)

// EnergyData は energy_data テーブルのレコード
type EnergyData struct {
	Date         string
	Hour         int
	MeasuredAt   time.Time
	Gen1         int
	Gen2         int
	Gen3         sql.NullInt64
	Gen4         sql.NullInt64
	Gen5         sql.NullInt64
	GenTotal     int
	Consumption  int
	Selling      int
	Buying       int
	IsFailed     bool
	ErrorMessage sql.NullString
	FetchedAt    time.Time
	RetriedAt    sql.NullTime
	CorrectedAt  sql.NullTime
}

// HourlyRecord はオムロンAPIから取得した1時間分のデータ
type HourlyRecord struct {
	Hour        int
	Gen1        int
	Gen2        int
	GenTotal    int
	Selling     int
	Buying      int
	Consumption int
}
