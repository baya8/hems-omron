package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultScanMaxHost    = 30
	MinScanMaxHost        = 2
	MaxScanMaxHost        = 254
	DefaultDeviceHostname = "solar-monitor"

	defaultProcNetRoutePath  = "/proc/net/route"
	defaultProcNetARPPath    = "/proc/net/arp"
	defaultProbeDialTimeout  = 200 * time.Millisecond
	defaultProbeInterval     = 100 * time.Millisecond
	defaultDNSLookupTimeout  = 1500 * time.Millisecond
	defaultVerifyDialTimeout = 1 * time.Second
	defaultVerifyIOTimeout   = 3 * time.Second

	rtfUp      = 0x1
	rtfGateway = 0x2
	atfCom     = 0x2
)

// LANInfo はデフォルトゲートウェイを持つ物理 LAN インターフェース情報
type LANInfo struct {
	IfaceName string
	SelfIP    net.IP
	GatewayIP net.IP
	Subnet    *net.IPNet
}

type arpEntry struct {
	IP     string
	MAC    string
	Device string
}

// Discoverer はブロードキャスト・ICMP・並列スキャンを使わずに計測ユニットを安全に探索する
type Discoverer struct {
	Port             string
	DeviceID         string
	Hostname         string
	KnownMAC         string
	ScanMaxHost      int
	ProbeDialTimeout time.Duration
	ProbeInterval    time.Duration

	ProcNetRoutePath string
	ProcNetARPPath   string
	DetectLANFunc    func() (*LANInfo, error)
	LookupHostFunc   func(ctx context.Context, host string, gatewayIP net.IP) ([]string, error)
	ProbeTCPFunc     func(ctx context.Context, addr string, timeout time.Duration) error
	VerifyFunc       func(ip string) error
	SleepFunc        func(d time.Duration)
}

// Discover は ARP キャッシュ -> DNS (solar-monitor) -> 完全直列 TCP:80 プローブ (.2..ScanMaxHost) の順に探索する
func (d *Discoverer) Discover(ctx context.Context, verifyDate string) (string, error) {
	port := d.Port
	if port == "" {
		port = "80"
	}
	hostname := strings.TrimSpace(d.Hostname)
	if hostname == "" {
		hostname = DefaultDeviceHostname
	}
	arpPath := d.ProcNetARPPath
	if arpPath == "" {
		arpPath = defaultProcNetARPPath
	}

	verify := d.VerifyFunc
	if verify == nil {
		verify = func(ip string) error {
			return verifyOmronCandidate(ip, port, d.DeviceID, verifyDate)
		}
	}

	detectLAN := d.DetectLANFunc
	if detectLAN == nil {
		routePath := d.ProcNetRoutePath
		if routePath == "" {
			routePath = defaultProcNetRoutePath
		}
		detectLAN = func() (*LANInfo, error) {
			return detectLANFromOS(routePath)
		}
	}

	lan, lanErr := detectLAN()
	if lanErr != nil {
		log.Printf("[Discovery] Failed to detect physical LAN info (Step 0/1 only): %v", lanErr)
	}

	tried := make(map[string]bool)

	// Step 0: 既存 ARP キャッシュの受動参照 (0 パケット)
	if d.KnownMAC != "" {
		knownMAC, err := normalizeMAC(d.KnownMAC)
		if err != nil {
			log.Printf("[Discovery] Step 0 skipped due to invalid known MAC %q: %v", d.KnownMAC, err)
		} else if knownMAC != "" {
			entries, err := readARPFile(arpPath)
			if err != nil {
				log.Printf("[Discovery] Step 0 ARP read failed: %v", err)
			} else {
				candidates := selectARPCandidates(entries, knownMAC, lan)
				for _, ip := range candidates {
					if tried[ip] || !isSafeCandidateIP(ip, lan) {
						continue
					}
					tried[ip] = true
					log.Printf("[Discovery] Step 0 (ARP) verifying candidate %s for MAC %s", ip, knownMAC)
					if err := verify(ip); err == nil {
						log.Printf("[Discovery] Found OMRON device via ARP cache: %s", ip)
						return ip, nil
					} else {
						log.Printf("[Discovery] Step 0 (ARP) candidate %s rejected: %v", ip, err)
					}
				}
			}
		}
	}

	// Step 1: ホスト名 (solar-monitor) の名前解決 (OS DNS + ルーター DNS 直接問い合わせ)
	lookupHost := d.LookupHostFunc
	if lookupHost == nil {
		lookupHost = defaultLookupHost
	}
	var gatewayIP net.IP
	if lan != nil {
		gatewayIP = lan.GatewayIP
	}
	dnsIPs, dnsErr := lookupHost(ctx, hostname, gatewayIP)
	if dnsErr != nil {
		log.Printf("[Discovery] Step 1 (DNS) lookup for %q returned error: %v", hostname, dnsErr)
	} else {
		for _, ip := range dnsIPs {
			if tried[ip] || !isSafeCandidateIP(ip, lan) {
				continue
			}
			tried[ip] = true
			log.Printf("[Discovery] Step 1 (DNS) verifying candidate %s for host %q", ip, hostname)
			if err := verify(ip); err == nil {
				log.Printf("[Discovery] Found OMRON device via DNS (%s): %s", hostname, ip)
				return ip, nil
			} else {
				log.Printf("[Discovery] Step 1 (DNS) candidate %s rejected: %v", ip, err)
			}
		}
	}

	// Step 2: 同一 /24 物理 LAN 内の完全直列・低速 TCP プローブ (.2 .. ScanMaxHost)
	if lan == nil || lan.SelfIP == nil || lan.SelfIP.To4() == nil {
		if lanErr != nil {
			return "", fmt.Errorf("cannot run LAN TCP probe without physical LAN info: %w", lanErr)
		}
		return "", errors.New("cannot run LAN TCP probe: physical LAN info is unavailable")
	}

	maxHost := d.ScanMaxHost
	if maxHost == 0 {
		maxHost = DefaultScanMaxHost
	} else if maxHost < MinScanMaxHost {
		maxHost = MinScanMaxHost
	} else if maxHost > MaxScanMaxHost {
		maxHost = MaxScanMaxHost
	}

	dialTimeout := d.ProbeDialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultProbeDialTimeout
	}
	interval := d.ProbeInterval
	if interval <= 0 {
		interval = defaultProbeInterval
	}

	probeTCP := d.ProbeTCPFunc
	if probeTCP == nil {
		probeTCP = defaultProbeTCP
	}
	sleepFn := d.SleepFunc
	if sleepFn == nil {
		sleepFn = time.Sleep
	}

	self4 := lan.SelfIP.To4()
	log.Printf("[Discovery] Step 2 (TCP:%s) starting sequential scan on %d.%d.%d.2-%d (iface=%s, timeout=%s, interval=%s)",
		port, self4[0], self4[1], self4[2], maxHost, lan.IfaceName, dialTimeout, interval)

	probedCount := 0
	for host := 2; host <= maxHost; host++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		candidate := fmt.Sprintf("%d.%d.%d.%d", self4[0], self4[1], self4[2], host)
		if tried[candidate] || !isSafeCandidateIP(candidate, lan) {
			continue
		}

		if probedCount > 0 {
			sleepFn(interval)
		}
		probedCount++

		addr := net.JoinHostPort(candidate, port)
		if err := probeTCP(ctx, addr, dialTimeout); err != nil {
			continue
		}

		tried[candidate] = true
		log.Printf("[Discovery] Step 2 (TCP:%s) port open on %s; verifying identity...", port, candidate)
		if err := verify(candidate); err == nil {
			log.Printf("[Discovery] Found OMRON device via sequential TCP probe: %s (probed %d host(s))", candidate, probedCount)
			return candidate, nil
		} else {
			log.Printf("[Discovery] Step 2 (TCP:%s) candidate %s rejected: %v", port, candidate, err)
		}
	}

	return "", fmt.Errorf("OMRON device not found on %d.%d.%d.2-%d (probed %d host(s))",
		self4[0], self4[1], self4[2], maxHost, probedCount)
}

func selectARPCandidates(entries []arpEntry, knownMAC string, lan *LANInfo) []string {
	var preferred []string
	var others []string
	for _, entry := range entries {
		if entry.MAC != knownMAC {
			continue
		}
		if lan != nil && lan.IfaceName != "" && entry.Device == lan.IfaceName {
			preferred = append(preferred, entry.IP)
		} else {
			others = append(others, entry.IP)
		}
	}
	return append(preferred, others...)
}

func normalizeMAC(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	hw, err := net.ParseMAC(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid MAC address %q: %w", raw, err)
	}
	if len(hw) != 6 {
		return "", fmt.Errorf("unsupported MAC address length (%d bytes) for %q", len(hw), raw)
	}
	mac := strings.ToLower(hw.String())
	if mac == "00:00:00:00:00:00" || mac == "ff:ff:ff:ff:ff:ff" {
		return "", fmt.Errorf("disallowed MAC address %q", raw)
	}
	return mac, nil
}

func parseProcNetRoute(r io.Reader) (string, net.IP, error) {
	scanner := bufio.NewScanner(r)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		if lineNum == 1 {
			continue // ヘッダー行をスキップ
		}
		fields := strings.Fields(scanner.Text())
		if len(fields) < 4 {
			continue
		}
		if fields[1] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(fields[3], 16, 64)
		if err != nil {
			continue
		}
		if flags&(rtfUp|rtfGateway) != (rtfUp | rtfGateway) {
			continue
		}
		gwVal, err := strconv.ParseUint(fields[2], 16, 32)
		if err != nil {
			continue
		}
		gw := net.IPv4(byte(gwVal), byte(gwVal>>8), byte(gwVal>>16), byte(gwVal>>24))
		if gw.IsUnspecified() {
			continue
		}
		return fields[0], gw, nil
	}
	if err := scanner.Err(); err != nil {
		return "", nil, err
	}
	return "", nil, errors.New("default gateway route not found in /proc/net/route")
}

func detectLANFromOS(routePath string) (*LANInfo, error) {
	f, err := os.Open(routePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	ifaceName, gatewayIP, err := parseProcNetRoute(f)
	if err != nil {
		return nil, err
	}

	iface, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return nil, fmt.Errorf("failed to inspect interface %q: %w", ifaceName, err)
	}

	addrs, err := iface.Addrs()
	if err != nil {
		return nil, fmt.Errorf("failed to list addresses on interface %q: %w", ifaceName, err)
	}

	gw4 := gatewayIP.To4()
	var fallbackLAN *LANInfo
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip4 := ipNet.IP.To4()
		if ip4 == nil || !ip4.IsPrivate() || ip4.IsLoopback() {
			continue
		}
		info := &LANInfo{
			IfaceName: ifaceName,
			SelfIP:    ip4,
			GatewayIP: gw4,
			Subnet:    ipNet,
		}
		if gw4 != nil && ipNet.Contains(gw4) {
			return info, nil
		}
		if gw4 != nil && ip4[0] == gw4[0] && ip4[1] == gw4[1] && ip4[2] == gw4[2] {
			fallbackLAN = info
		}
	}
	if fallbackLAN != nil {
		return fallbackLAN, nil
	}
	return nil, fmt.Errorf("no private IPv4 address matching gateway %s found on interface %q", gatewayIP, ifaceName)
}

func parseProcNetARP(r io.Reader) []arpEntry {
	var entries []arpEntry
	scanner := bufio.NewScanner(r)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		if lineNum == 1 {
			continue // ヘッダー行をスキップ
		}
		fields := strings.Fields(scanner.Text())
		if len(fields) < 6 {
			continue
		}
		flags, err := strconv.ParseUint(strings.TrimPrefix(strings.ToLower(fields[2]), "0x"), 16, 64)
		if err != nil || flags&atfCom == 0 {
			continue
		}
		mac, err := normalizeMAC(fields[3])
		if err != nil || mac == "" {
			continue
		}
		entries = append(entries, arpEntry{
			IP:     fields[0],
			MAC:    mac,
			Device: fields[5],
		})
	}
	return entries
}

func readARPFile(arpPath string) ([]arpEntry, error) {
	f, err := os.Open(arpPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseProcNetARP(f), nil
}

// LookupMACInARPFile は指定された ARP テーブルファイルから IP に対応する正規化済み MAC アドレスを返す
func LookupMACInARPFile(arpPath, ip string) string {
	targetIP := strings.TrimSpace(ip)
	if targetIP == "" {
		return ""
	}
	entries, err := readARPFile(arpPath)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IP == targetIP {
			return entry.MAC
		}
	}
	return ""
}

func isSafeCandidateIP(ipStr string, lan *LANInfo) bool {
	parsed := net.ParseIP(strings.TrimSpace(ipStr))
	if parsed == nil {
		return false
	}
	ip4 := parsed.To4()
	if ip4 == nil {
		return false
	}
	if !ip4.IsPrivate() || ip4.IsLoopback() || ip4.IsMulticast() {
		return false
	}
	if ip4[3] == 0 || ip4[3] == 255 {
		return false
	}
	if lan != nil {
		if lan.SelfIP != nil && ip4.Equal(lan.SelfIP.To4()) {
			return false
		}
		if lan.GatewayIP != nil && ip4.Equal(lan.GatewayIP.To4()) {
			return false
		}
		if lan.Subnet != nil && !lan.Subnet.Contains(ip4) {
			return false
		}
	}
	return true
}

func defaultLookupHost(ctx context.Context, host string, gatewayIP net.IP) ([]string, error) {
	seen := make(map[string]bool)
	var ips []string
	var lastErr error

	addIPs := func(found []string) {
		for _, ip := range found {
			parsed := net.ParseIP(ip)
			if parsed == nil || parsed.To4() == nil {
				continue
			}
			s := parsed.To4().String()
			if !seen[s] {
				seen[s] = true
				ips = append(ips, s)
			}
		}
	}

	sysCtx, cancelSys := context.WithTimeout(ctx, defaultDNSLookupTimeout)
	defer cancelSys()
	if found, err := net.DefaultResolver.LookupHost(sysCtx, host); err == nil {
		addIPs(found)
	} else {
		lastErr = err
	}

	if gatewayIP != nil && gatewayIP.To4() != nil {
		gwAddr := net.JoinHostPort(gatewayIP.To4().String(), "53")
		routerResolver := &net.Resolver{
			PreferGo: true,
			Dial: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				d := net.Dialer{Timeout: defaultDNSLookupTimeout}
				return d.DialContext(dialCtx, "udp", gwAddr)
			},
		}
		gwCtx, cancelGW := context.WithTimeout(ctx, defaultDNSLookupTimeout)
		defer cancelGW()
		if found, err := routerResolver.LookupHost(gwCtx, host); err == nil {
			addIPs(found)
		} else {
			lastErr = err
		}
	}

	if len(ips) > 0 {
		return ips, nil
	}
	return nil, lastErr
}

func defaultProbeTCP(ctx context.Context, addr string, timeout time.Duration) error {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

func verifyOmronCandidate(ip, port, deviceID, verifyDate string) error {
	if verifyDate == "" {
		verifyDate = time.Now().In(jst).AddDate(0, 0, -1).Format("20060102")
	}
	start := verifyDate + "00"
	end := verifyDate + "23"
	path := fmt.Sprintf("/getinfo.cgi?%s&0&%s&%s&IG1&IG2&IG0&ISI&IBI", deviceID, start, end)

	raw, err := fetchRawHTTPFromAddr(net.JoinHostPort(ip, port), ip, path, defaultVerifyDialTimeout, defaultVerifyIOTimeout)
	if err != nil {
		return err
	}
	if strings.Contains(strings.ToLower(raw), "<html") {
		return errors.New("response looks like HTML, not OMRON CGI")
	}

	startIdx := strings.Index(raw, "{")
	endIdx := strings.LastIndex(raw, "}")
	if startIdx == -1 || endIdx <= startIdx {
		return errors.New("invalid response format")
	}
	parts := strings.Split(raw[startIdx+1:endIdx], "&")
	if len(parts) < 8 {
		return fmt.Errorf("insufficient data parts: %d", len(parts))
	}
	if len(strings.Split(parts[5], ",")) < 24 {
		return fmt.Errorf("unexpected IG0 field count: %d", len(strings.Split(parts[5], ",")))
	}
	if _, err := parseHourlyResponse(raw); err != nil {
		return err
	}
	return nil
}
