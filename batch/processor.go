package main

import (
	"fmt"
	"log"
	"time"
)

type BatchProcessor struct {
	DB     *DB
	Client *OmronClient
}

func NewBatchProcessor(db *DB, client *OmronClient) *BatchProcessor {
	return &BatchProcessor{
		DB:     db,
		Client: client,
	}
}

// RunBackfill は指定された範囲のデータを一括取得する（失敗しても DB には失敗レコードを記録しない）
func (p *BatchProcessor) RunBackfill(start, end string) error {
	startTime, err := time.Parse("20060102", start)
	if err != nil {
		return fmt.Errorf("invalid start date %q: %w", start, err)
	}
	endTime, err := time.Parse("20060102", end)
	if err != nil {
		return fmt.Errorf("invalid end date %q: %w", end, err)
	}
	if startTime.After(endTime) {
		return fmt.Errorf("start date %s is after end date %s", start, end)
	}

	log.Printf("Running backfill from %s to %s...", start, end)

	failedCount := 0
	for d := startTime; !d.After(endTime); d = d.AddDate(0, 0, 1) {
		dateStr := d.Format("20060102")

		// すでに取得済みならスキップ
		isFetched, err := p.DB.IsDateFetched(dateStr)
		if err != nil {
			log.Printf("Error checking fetch status for %s: %v", dateStr, err)
		} else if isFetched {
			log.Printf("Date %s : skipped", dateStr)
			continue
		}

		// バックフィル時は失敗を記録しない (false)
		if err := p.ProcessDate(dateStr, false); err != nil {
			failedCount++
		}
		time.Sleep(100 * time.Millisecond)
	}

	if failedCount > 0 {
		return fmt.Errorf("backfill completed with %d failed date(s)", failedCount)
	}
	return nil
}

// ProcessDate は特定の日付のデータを取得してDBに保存する
func (p *BatchProcessor) ProcessDate(date string, recordFailure bool) error {
	records, err := p.Client.FetchHourlyData(date)
	if err != nil {
		log.Printf("Error fetching data for %s: %v", date, err)
		if recordFailure {
			if saveErr := p.DB.SaveDailyFailedRecords(date, err.Error()); saveErr != nil {
				log.Printf("Error saving failed records for %s: %v", date, saveErr)
			}
		}
		return fmt.Errorf("failed to fetch data for %s: %w", date, err)
	}

	if err := p.DB.SaveDailyData(date, records); err != nil {
		log.Printf("Error saving data for %s: %v", date, err)
		return fmt.Errorf("failed to save data for %s: %w", date, err)
	}
	log.Printf("Successfully processed data for %s", date)
	return nil
}

// RetryFailedDates は過去に失敗したデータを再取得する
func (p *BatchProcessor) RetryFailedDates(excludeDates ...string) error {
	failedDates, err := p.DB.GetFailedDates()
	if err != nil {
		log.Printf("Error getting failed dates: %v", err)
		return fmt.Errorf("failed to get failed dates: %w", err)
	}

	if len(failedDates) == 0 {
		return nil
	}

	excluded := make(map[string]struct{}, len(excludeDates))
	for _, d := range excludeDates {
		excluded[d] = struct{}{}
	}

	log.Printf("Retrying failed dates: %v", failedDates)
	failedCount := 0
	for _, fd := range failedDates {
		if _, skip := excluded[fd]; skip {
			continue
		}
		// リトライ時は失敗を記録（更新）する (true)
		if err := p.ProcessDate(fd, true); err != nil {
			failedCount++
		}
	}

	if failedCount > 0 {
		return fmt.Errorf("retry failed for %d date(s)", failedCount)
	}
	return nil
}
