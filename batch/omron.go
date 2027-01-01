package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"
)

const (
	tcpDialTimeout   = 5 * time.Second
	tcpIOTimeout     = 10 * time.Second
	maxResponseBytes = 1 << 20 // 1MB
)

type deviceDiscoverer interface {
	Discover(ctx context.Context, verifyDate string) (string, error)
}

type OmronClient struct {
	IP           string
	FallbackIP   string
	Port         string
	DeviceID     string
	Discoverer   deviceDiscoverer
	OnVerifiedIP func(ip string)

	discoveryAttempted bool
	verifiedRecorded   bool
}

func (c *OmronClient) FetchHourlyData(date string) ([]HourlyRecord, error) {
	var firstErr error

	if c.IP != "" {
		records, err := c.fetchHourlyDataOnce(c.IP, date)
		if err == nil {
			c.recordVerified(c.IP)
			return records, nil
		}
		firstErr = err
	}

	if c.FallbackIP != "" && c.FallbackIP != c.IP {
		log.Printf("[Discovery] Connection to %s failed (%v); trying fallback IP %s", c.IP, firstErr, c.FallbackIP)
		records, err := c.fetchHourlyDataOnce(c.FallbackIP, date)
		if err == nil {
			c.IP = c.FallbackIP
			c.FallbackIP = ""
			c.recordVerified(c.IP)
			return records, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}

	if c.Discoverer != nil && !c.discoveryAttempted {
		c.discoveryAttempted = true
		log.Printf("[Discovery] Connection failed; starting safe IP discovery...")
		discoveredIP, discErr := c.Discoverer.Discover(context.Background(), date)
		if discErr == nil && discoveredIP != "" {
			records, fetchErr := c.fetchHourlyDataOnce(discoveredIP, date)
			if fetchErr == nil {
				log.Printf("[Discovery] Switched OMRON IP: %s -> %s", c.IP, discoveredIP)
				c.IP = discoveredIP
				c.FallbackIP = ""
				c.recordVerified(c.IP)
				return records, nil
			}
			return nil, fmt.Errorf("failed to fetch data from discovered IP %s: %w", discoveredIP, fetchErr)
		}
		if discErr != nil {
			log.Printf("[Discovery] Device discovery failed: %v", discErr)
			if firstErr != nil {
				return nil, fmt.Errorf("%w (auto-discovery failed: %v)", firstErr, discErr)
			}
			return nil, fmt.Errorf("auto-discovery failed: %w", discErr)
		}
	}

	if firstErr != nil {
		return nil, firstErr
	}
	return nil, fmt.Errorf("OMRON IP is not configured")
}

func (c *OmronClient) fetchHourlyDataOnce(ip, date string) ([]HourlyRecord, error) {
	// IG1: PCS1, IG2: PCS2, IG0: Total, ISI: Sold, IBI: Bought
	start := date + "00"
	end := date + "23"
	path := fmt.Sprintf("/getinfo.cgi?%s&0&%s&%s&IG1&IG2&IG0&ISI&IBI", c.DeviceID, start, end)

	raw, err := c.fetchRawHTTPToIP(ip, path)
	if err != nil {
		return nil, err
	}

	return parseHourlyResponse(raw)
}

func (c *OmronClient) recordVerified(ip string) {
	if c.OnVerifiedIP == nil || c.verifiedRecorded || ip == "" {
		return
	}
	c.verifiedRecorded = true
	c.OnVerifiedIP(ip)
}

func parseHourlyResponse(raw string) ([]HourlyRecord, error) {
	startIdx := strings.Index(raw, "{")
	endIdx := strings.LastIndex(raw, "}")
	if startIdx == -1 || endIdx <= startIdx {
		return nil, fmt.Errorf("invalid response format")
	}

	data := raw[startIdx+1 : endIdx]
	parts := strings.Split(data, "&")
	if len(parts) < 8 {
		return nil, fmt.Errorf("insufficient data parts: %d", len(parts))
	}

	// 3:IG1, 4:IG2, 5:IG0, 6:ISI, 7:IBI
	gens1 := strings.Split(parts[3], ",")
	gens2 := strings.Split(parts[4], ",")
	gensT := strings.Split(parts[5], ",")
	sells := strings.Split(parts[6], ",")
	buys := strings.Split(parts[7], ",")

	records := make([]HourlyRecord, 0, 24)
	for i := 0; i < 24; i++ {
		var g1, g2, gT, s, b int
		if i < len(gens1) {
			fmt.Sscanf(gens1[i], "%d", &g1)
		}
		if i < len(gens2) {
			fmt.Sscanf(gens2[i], "%d", &g2)
		}
		if i < len(gensT) {
			fmt.Sscanf(gensT[i], "%d", &gT)
		}
		if i < len(sells) {
			fmt.Sscanf(sells[i], "%d", &s)
		}
		if i < len(buys) {
			fmt.Sscanf(buys[i], "%d", &b)
		}

		records = append(records, HourlyRecord{
			Hour:        i,
			Gen1:        g1,
			Gen2:        g2,
			GenTotal:    gT,
			Selling:     s,
			Buying:      b,
			Consumption: gT + b - s,
		})
	}

	return records, nil
}

func (c *OmronClient) fetchRawHTTPToIP(ip, path string) (string, error) {
	port := c.Port
	if port == "" {
		port = "80"
	}
	return fetchRawHTTPFromAddr(net.JoinHostPort(ip, port), ip, path, tcpDialTimeout, tcpIOTimeout)
}

func fetchRawHTTPFromAddr(addr, host, path string, dialTimeout, ioTimeout time.Duration) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, dialTimeout)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(ioTimeout)); err != nil {
		return "", err
	}

	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n", path, host); err != nil {
		return "", err
	}

	var sb strings.Builder
	_, err = io.Copy(&sb, io.LimitReader(conn, maxResponseBytes+1))
	if err != nil {
		return "", err
	}
	if int64(sb.Len()) > maxResponseBytes {
		return "", fmt.Errorf("response exceeds maximum allowed size (%d bytes)", maxResponseBytes)
	}

	return sb.String(), nil
}
