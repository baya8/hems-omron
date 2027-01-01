package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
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
	deviceID, err := requireEnv("OMRON_DEVICE_ID")
	if err != nil {
		log.Fatal(err)
	}

	// 任意の環境変数を取得（未設定・変更時は自動探索＋DBキャッシュで追従）
	envIP := strings.TrimSpace(os.Getenv("OMRON_IP"))
	envMAC, err := normalizeMAC(os.Getenv("OMRON_MAC"))
	if err != nil {
		log.Fatalf("Invalid OMRON_MAC: %v", err)
	}
	scanMaxHost := DefaultScanMaxHost
	if rawMaxHost := strings.TrimSpace(os.Getenv("OMRON_SCAN_MAX_HOST")); rawMaxHost != "" {
		parsed, err := strconv.Atoi(rawMaxHost)
		if err != nil || parsed < MinScanMaxHost || parsed > MaxScanMaxHost {
			log.Fatalf("Invalid OMRON_SCAN_MAX_HOST %q: must be an integer between %d and %d", rawMaxHost, MinScanMaxHost, MaxScanMaxHost)
		}
		scanMaxHost = parsed
	}

	// DB接続とクライアント初期化
	db, err := ConnectDB(dsn)
	if err != nil {
		log.Fatalf("Failed to connect to DB: %v", err)
	}
	defer db.Close()

	if err := db.EnsureSystemStateTable(); err != nil {
		log.Fatalf("Failed to ensure system_state table: %v", err)
	}

	cachedIP, err := db.GetSystemState(stateKeyOmronLastIP)
	if err != nil {
		log.Printf("Warning: failed to read %s from system_state: %v", stateKeyOmronLastIP, err)
	}
	cachedMAC, err := db.GetSystemState(stateKeyOmronLastMAC)
	if err != nil {
		log.Printf("Warning: failed to read %s from system_state: %v", stateKeyOmronLastMAC, err)
	}

	initialIP := envIP
	fallbackIP := ""
	if cachedIP != "" {
		initialIP = cachedIP
		if envIP != "" && envIP != cachedIP {
			fallbackIP = envIP
		}
	}

	knownMAC := cachedMAC
	if envMAC != "" {
		knownMAC = envMAC
	}

	discoverer := &Discoverer{
		DeviceID:    deviceID,
		KnownMAC:    knownMAC,
		ScanMaxHost: scanMaxHost,
	}

	client := &OmronClient{
		IP:         initialIP,
		FallbackIP: fallbackIP,
		DeviceID:   deviceID,
		Discoverer: discoverer,
		OnVerifiedIP: func(ip string) {
			if err := db.SetSystemState(stateKeyOmronLastIP, ip); err != nil {
				log.Printf("[Discovery] Failed to save %s (%s): %v", stateKeyOmronLastIP, ip, err)
			}
			if mac := LookupMACInARPFile(defaultProcNetARPPath, ip); mac != "" {
				if err := db.SetSystemState(stateKeyOmronLastMAC, mac); err != nil {
					log.Printf("[Discovery] Failed to save %s (%s): %v", stateKeyOmronLastMAC, mac, err)
				}
				discoverer.KnownMAC = mac
			}
		},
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
