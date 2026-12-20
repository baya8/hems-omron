package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"time"
)

func main() {
	// フラグ設定
	targetDate := flag.String("date", "", "Target date (YYYYMMDD). When omitted, processes today, yesterday, and retries failed dates.")
	startDate := flag.String("start", "", "Start date for bulk import (YYYYMMDD).")
	endDate := flag.String("end", "", "End date for bulk import (YYYYMMDD). Default is yesterday.")
	flag.Parse()

	// 必須の環境変数を取得
	dsn, err := requireEnv("DB_DSN")
	if err != nil {
		log.Fatal(err)
	}
	omronIP, err := requireEnv("OMRON_IP")
	if err != nil {
		log.Fatal(err)
	}
	deviceID, err := requireEnv("OMRON_DEVICE_ID")
	if err != nil {
		log.Fatal(err)
	}

	// DB接続とクライアント初期化
	db, err := ConnectDB(dsn)
	if err != nil {
		log.Fatalf("Failed to connect to DB: %v", err)
	}
	defer db.Close()

	client := &OmronClient{
		IP:       omronIP,
		DeviceID: deviceID,
	}

	// プロセッサの生成
	processor := NewBatchProcessor(db, client)

	// 1. バックフィルモード（範囲指定）
	if *startDate != "" {
		if *endDate == "" {
			*endDate = time.Now().In(jst).AddDate(0, 0, -1).Format("20060102")
		}
		if err := processor.RunBackfill(*startDate, *endDate); err != nil {
			log.Fatalf("Bulk import failed: %v", err)
		}
		log.Println("Bulk import finished.")
		return
	}

	// 2. 単発指定モード（指定日のみ処理）
	if *targetDate != "" {
		if _, err := time.Parse("20060102", *targetDate); err != nil {
			log.Fatalf("Invalid target date %q: %v", *targetDate, err)
		}
		log.Printf("Starting batch for specified date: %s", *targetDate)
		if err := processor.ProcessDate(*targetDate, true); err != nil {
			log.Fatalf("Batch failed for date %s: %v", *targetDate, err)
		}
		log.Println("Batch finished.")
		return
	}

	// 3. 定期実行モード（当日分・前日分の更新と過去失敗分のリトライ）
	now := time.Now().In(jst)
	today := now.Format("20060102")
	yesterday := now.AddDate(0, 0, -1).Format("20060102")

	var hasErr bool

	log.Printf("Starting batch for date: %s", today)
	if err := processor.ProcessDate(today, true); err != nil {
		hasErr = true
	}

	// 前日分も確実に更新する（前日の最終データ確定のため）
	log.Printf("Also updating yesterday: %s", yesterday)
	if err := processor.ProcessDate(yesterday, true); err != nil {
		hasErr = true
	}

	// 過去の失敗分のリトライ（同一実行で処理済みの当日分・前日分は除外）
	if err := processor.RetryFailedDates(today, yesterday); err != nil {
		hasErr = true
	}

	if hasErr {
		log.Fatalf("Batch finished with errors.")
	}
	log.Println("Batch finished.")
}

// requireEnv は必須の環境変数を取得し、存在しない場合はエラーを返す
func requireEnv(key string) (string, error) {
	value := os.Getenv(key)
	if value == "" {
		return "", fmt.Errorf("required environment variable %s is not set", key)
	}
	return value, nil
}
