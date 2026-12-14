//go:build integration

package main

import (
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type mockOmronServer struct {
	ln       net.Listener
	host     string
	port     string
	mu       sync.Mutex
	handlers map[string]string
	requests []string
}

func startMockOmronServer(t *testing.T) *mockOmronServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to start mock omron server: %v", err)
	}
	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("failed to parse listener addr: %v", err)
	}

	s := &mockOmronServer{
		ln:       ln,
		host:     host,
		port:     port,
		handlers: make(map[string]string),
	}

	go s.serve()
	t.Cleanup(func() {
		_ = s.ln.Close()
	})
	return s
}

func (s *mockOmronServer) SetResponse(date, rawBody string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[date] = rawBody
}

func (s *mockOmronServer) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.requests))
	copy(out, s.requests)
	return out
}

func (s *mockOmronServer) ResetRequests() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = nil
}

func (s *mockOmronServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			buf := make([]byte, 2048)
			n, err := c.Read(buf)
			if err != nil || n == 0 {
				return
			}
			reqLine := strings.SplitN(string(buf[:n]), "\r\n", 2)[0]

			s.mu.Lock()
			s.requests = append(s.requests, reqLine)
			var resp string
			for date, body := range s.handlers {
				if strings.Contains(reqLine, date+"00&"+date+"23") {
					resp = body
					break
				}
			}
			s.mu.Unlock()

			if resp == "" {
				resp = "HTTP/1.1 500 Internal Server Error\r\n\r\ninvalid"
			}
			_, _ = c.Write([]byte(resp))
		}(conn)
	}
}

func buildMockHourlyHTTPResponse(deviceID, date string, gen1At12, gen2At12, sellAt12, buyAll int) string {
	g1 := make([]string, 24)
	g2 := make([]string, 24)
	gT := make([]string, 24)
	sell := make([]string, 24)
	buy := make([]string, 24)
	for i := 0; i < 24; i++ {
		g1[i] = "0"
		g2[i] = "0"
		gT[i] = "0"
		sell[i] = "0"
		buy[i] = fmt.Sprintf("%d", buyAll)
	}
	g1[12] = fmt.Sprintf("%d", gen1At12)
	g2[12] = fmt.Sprintf("%d", gen2At12)
	gT[12] = fmt.Sprintf("%d", gen1At12+gen2At12)
	sell[12] = fmt.Sprintf("%d", sellAt12)

	body := strings.Join([]string{
		deviceID, "0", date,
		strings.Join(g1, ","),
		strings.Join(g2, ","),
		strings.Join(gT, ","),
		strings.Join(sell, ","),
		strings.Join(buy, ","),
	}, "&")
	return "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\n{" + body + "}"
}

func setupIntegrationDB(t *testing.T) *DB {
	t.Helper()
	dsn := os.Getenv("TEST_DB_DSN")
	if dsn == "" {
		t.Skip("TEST_DB_DSN is not set; skipping MariaDB integration tests")
	}

	db, err := ConnectDB(dsn)
	if err != nil {
		t.Fatalf("failed to connect to MariaDB: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
	})

	createTableSQL := `
	CREATE TABLE IF NOT EXISTS energy_data (
		date DATE NOT NULL,
		hour TINYINT NOT NULL,
		gen_1 INT NOT NULL DEFAULT 0,
		gen_2 INT NOT NULL DEFAULT 0,
		gen_3 INT NOT NULL DEFAULT 0,
		gen_4 INT NOT NULL DEFAULT 0,
		gen_5 INT NOT NULL DEFAULT 0,
		gen_total INT NOT NULL DEFAULT 0,
		consumption INT NOT NULL DEFAULT 0,
		selling INT NOT NULL DEFAULT 0,
		buying INT NOT NULL DEFAULT 0,
		is_failed BOOLEAN NOT NULL DEFAULT FALSE,
		error_message TEXT DEFAULT NULL,
		fetched_at DATETIME NOT NULL,
		retried_at DATETIME DEFAULT NULL,
		corrected_at DATETIME DEFAULT NULL,
		PRIMARY KEY (date, hour)
	);`
	if _, err := db.conn.Exec(createTableSQL); err != nil {
		t.Fatalf("failed to ensure energy_data table: %v", err)
	}
	if _, err := db.conn.Exec("TRUNCATE TABLE energy_data"); err != nil {
		t.Fatalf("failed to truncate energy_data: %v", err)
	}

	return db
}

func fetchRowForCheck(t *testing.T, db *DB, date string, hour int) EnergyData {
	t.Helper()
	var row EnergyData
	var dt time.Time
	err := db.conn.QueryRow(`
		SELECT date, hour, gen_1, gen_2, gen_total, consumption, selling, buying,
		       is_failed, error_message, fetched_at, retried_at
		FROM energy_data
		WHERE date = ? AND hour = ?`, date, hour).Scan(
		&dt, &row.Hour, &row.Gen1, &row.Gen2, &row.GenTotal,
		&row.Consumption, &row.Selling, &row.Buying,
		&row.IsFailed, &row.ErrorMessage, &row.FetchedAt, &row.RetriedAt,
	)
	if err != nil {
		t.Fatalf("failed to query row (%s %02d): %v", date, hour, err)
	}
	row.Date = dt.Format("2006-01-02")
	return row
}

func TestUsecase_FetchReFetchRetryAndBackfill(t *testing.T) {
	db := setupIntegrationDB(t)
	srv := startMockOmronServer(t)

	client := &OmronClient{
		IP:       srv.host,
		Port:     srv.port,
		DeviceID: "DEV001",
	}
	processor := NewBatchProcessor(db, client)

	// ユースケース1: 初回取得（正常系）
	srv.SetResponse("20260101", buildMockHourlyHTTPResponse("DEV001", "20260101", 1000, 500, 900, 100))
	processor.ProcessDate("20260101", true)

	ok, err := db.IsDateFetched("20260101")
	if err != nil || !ok {
		t.Fatalf("expected 20260101 to be fetched completely, ok=%v err=%v", ok, err)
	}
	row12 := fetchRowForCheck(t, db, "20260101", 12)
	if row12.GenTotal != 1500 || row12.Consumption != 700 || row12.IsFailed {
		t.Fatalf("unexpected hour 12 data after initial fetch: %+v", row12)
	}
	if row12.ErrorMessage.Valid || row12.RetriedAt.Valid {
		t.Fatalf("expected NULL error_message and retried_at on initial fetch, got %+v", row12)
	}

	// ユースケース2: 正常データの再取得（error_message='recovered' や retried_at がセットされないこと）
	srv.SetResponse("20260101", buildMockHourlyHTTPResponse("DEV001", "20260101", 1200, 800, 1100, 100))
	processor.ProcessDate("20260101", true)

	row12Updated := fetchRowForCheck(t, db, "20260101", 12)
	if row12Updated.GenTotal != 2000 || row12Updated.Consumption != 1000 {
		t.Fatalf("expected updated values on re-fetch, got %+v", row12Updated)
	}
	if row12Updated.ErrorMessage.Valid || row12Updated.RetriedAt.Valid {
		t.Fatalf("expected NULL error_message and retried_at when re-fetching healthy record, got error_message=%+v retried_at=%+v",
			row12Updated.ErrorMessage, row12Updated.RetriedAt)
	}

	// ユースケース3: 取得失敗の記録と RetryFailedDates による復旧（excludeDate の除外含む）
	srv.SetResponse("20260102", "HTTP/1.1 500 Internal Server Error\r\n\r\nbroken")
	srv.SetResponse("20260103", "HTTP/1.1 500 Internal Server Error\r\n\r\nbroken")
	processor.ProcessDate("20260102", true)
	processor.ProcessDate("20260103", true)

	failedRow := fetchRowForCheck(t, db, "20260102", 12)
	if !failedRow.IsFailed || !failedRow.ErrorMessage.Valid {
		t.Fatalf("expected failed record for 20260102, got %+v", failedRow)
	}

	// 20260102・20260103 を正常応答に切り替え、20260103 を除外してリトライする
	srv.SetResponse("20260102", buildMockHourlyHTTPResponse("DEV001", "20260102", 600, 400, 300, 50))
	srv.SetResponse("20260103", buildMockHourlyHTTPResponse("DEV001", "20260103", 700, 300, 200, 50))
	processor.RetryFailedDates("20260103")

	recoveredRow := fetchRowForCheck(t, db, "20260102", 12)
	if recoveredRow.IsFailed {
		t.Fatalf("expected 20260102 to recover, got %+v", recoveredRow)
	}
	if !recoveredRow.ErrorMessage.Valid || recoveredRow.ErrorMessage.String != "recovered" {
		t.Fatalf("expected error_message='recovered', got %+v", recoveredRow.ErrorMessage)
	}
	if !recoveredRow.RetriedAt.Valid {
		t.Fatalf("expected retried_at to be set on recovery")
	}
	if recoveredRow.GenTotal != 1000 || recoveredRow.Consumption != 750 {
		t.Fatalf("unexpected recovered metrics: %+v", recoveredRow)
	}

	stillFailedRow := fetchRowForCheck(t, db, "20260103", 12)
	if !stillFailedRow.IsFailed {
		t.Fatalf("expected excluded date 20260103 to remain failed, got %+v", stillFailedRow)
	}

	// ユースケース4: バックフィル（取得済みスキップ・未取得取得・失敗時は記録しない）
	srv.SetResponse("20260104", buildMockHourlyHTTPResponse("DEV001", "20260104", 500, 500, 400, 80))
	srv.ResetRequests()

	processor.RunBackfill("20260101", "20260104")

	reqs := srv.Requests()
	for _, r := range reqs {
		if strings.Contains(r, "2026010100") || strings.Contains(r, "2026010200") {
			t.Fatalf("expected already-fetched dates to be skipped in backfill, but got request: %s", r)
		}
	}
	if ok, err := db.IsDateFetched("20260104"); err != nil || !ok {
		t.Fatalf("expected 20260104 to be fetched by backfill, ok=%v err=%v", ok, err)
	}

	// バックフィル中の失敗は DB に記録されない
	srv.SetResponse("20260105", "HTTP/1.1 500 Internal Server Error\r\n\r\nbroken")
	processor.RunBackfill("20260105", "20260105")

	var count0105 int
	if err := db.conn.QueryRow("SELECT COUNT(*) FROM energy_data WHERE date = '20260105'").Scan(&count0105); err != nil {
		t.Fatalf("failed to count 20260105 rows: %v", err)
	}
	if count0105 != 0 {
		t.Fatalf("expected no failed rows recorded during backfill, got %d", count0105)
	}
}
