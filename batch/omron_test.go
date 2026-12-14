package main

import (
	"strings"
	"testing"
)

func TestParseHourlyResponse_Valid(t *testing.T) {
	// 24時間分のテストデータを生成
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
		buy[i] = "100"
	}
	// 12時だけ発電・売電あり
	g1[12] = "1200"
	g2[12] = "800"
	gT[12] = "2000"
	sell[12] = "1500"
	buy[12] = "50"

	body := strings.Join([]string{
		"DEV001", "0", "20260101",
		strings.Join(g1, ","),
		strings.Join(g2, ","),
		strings.Join(gT, ","),
		strings.Join(sell, ","),
		strings.Join(buy, ","),
	}, "&")
	raw := "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\n{" + body + "}"

	records, err := parseHourlyResponse(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(records) != 24 {
		t.Fatalf("expected 24 records, got %d", len(records))
	}

	// 0時: 発電0, 買電100, 売電0 -> 消費100
	if records[0].Hour != 0 || records[0].Buying != 100 || records[0].Consumption != 100 {
		t.Errorf("unexpected hour 0 record: %+v", records[0])
	}

	// 12時: 発電合計2000 (1200+800), 売電1500, 買電50 -> 消費550
	got12 := records[12]
	want12 := HourlyRecord{
		Hour:        12,
		Gen1:        1200,
		Gen2:        800,
		GenTotal:    2000,
		Selling:     1500,
		Buying:      50,
		Consumption: 550,
	}
	if got12 != want12 {
		t.Errorf("hour 12 mismatch: got %+v, want %+v", got12, want12)
	}
}

func TestParseHourlyResponse_ShortAndNonNumeric(t *testing.T) {
	// 24要素未満かつ非数値・空文字を含むレスポンス
	raw := "{DEV001&0&20260101&100,-&200,&300,abc&50&20}"

	records, err := parseHourlyResponse(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(records) != 24 {
		t.Fatalf("expected 24 records, got %d", len(records))
	}

	// 0時: g1=100, g2=200, gT=300, s=50, b=20 -> consumption=270
	want0 := HourlyRecord{
		Hour:        0,
		Gen1:        100,
		Gen2:        200,
		GenTotal:    300,
		Selling:     50,
		Buying:      20,
		Consumption: 270,
	}
	if records[0] != want0 {
		t.Errorf("hour 0 mismatch: got %+v, want %+v", records[0], want0)
	}

	// 1時: 非数値・空文字・要素不足はいずれも 0 になる
	want1 := HourlyRecord{Hour: 1}
	if records[1] != want1 {
		t.Errorf("hour 1 mismatch: got %+v, want %+v", records[1], want1)
	}

	// 23時: 要素不足は 0 になる
	want23 := HourlyRecord{Hour: 23}
	if records[23] != want23 {
		t.Errorf("hour 23 mismatch: got %+v, want %+v", records[23], want23)
	}
}

func TestParseHourlyResponse_Errors(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{
			name:    "missing braces",
			raw:     "HTTP/1.1 200 OK\r\n\r\nno braces here",
			wantErr: "invalid response format",
		},
		{
			name:    "reversed braces",
			raw:     "}invalid{",
			wantErr: "invalid response format",
		},
		{
			name:    "empty braces",
			raw:     "{}",
			wantErr: "insufficient data parts",
		},
		{
			name:    "too few ampersand parts",
			raw:     "{DEV001&0&20260101&1,2&3,4}",
			wantErr: "insufficient data parts",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseHourlyResponse(tc.raw)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}
