package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildValidOmronRawResponse(deviceID, date string) string {
	vals := make([]string, 24)
	for i := range vals {
		vals[i] = "100"
	}
	joined := strings.Join(vals, ",")
	body := strings.Join([]string{deviceID, "0", date, joined, joined, joined, joined, joined}, "&")
	return "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\n{" + body + "}"
}

func makeTestLAN(iface, selfIP, gwIP, cidr string) *LANInfo {
	_, subnet, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(err)
	}
	return &LANInfo{
		IfaceName: iface,
		SelfIP:    net.ParseIP(selfIP).To4(),
		GatewayIP: net.ParseIP(gwIP).To4(),
		Subnet:    subnet,
	}
}

func TestNormalizeMAC(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "empty", in: "   ", want: ""},
		{name: "lowercase colon", in: "aa:bb:cc:dd:ee:ff", want: "aa:bb:cc:dd:ee:ff"},
		{name: "uppercase hyphen", in: "AA-BB-CC-DD-EE-01", want: "aa:bb:cc:dd:ee:01"},
		{name: "all zero rejected", in: "00:00:00:00:00:00", wantErr: true},
		{name: "broadcast rejected", in: "ff:ff:ff:ff:ff:ff", wantErr: true},
		{name: "invalid string", in: "not-a-mac", wantErr: true},
		{name: "unsupported length", in: "00:11:22:33:44:55:66:77", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeMAC(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got nil", tc.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseProcNetRoute(t *testing.T) {
	routeData := strings.Join([]string{
		"Iface\tDestination\tGateway\tFlags\tRefCnt\tUse\tMetric\tMask\tMTU\tWindow\tIRTT",
		"docker0\t000011AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0",
		"br-test\t000012AC\t00000000\t0001\t0\t0\t0\t0000FFFF\t0\t0\t0",
		"eth0\t0001A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0",
		"eth0\t00000000\t0101A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0",
	}, "\n")

	iface, gw, err := parseProcNetRoute(strings.NewReader(routeData))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if iface != "eth0" {
		t.Errorf("iface mismatch: got %q, want %q", iface, "eth0")
	}
	if gw.String() != "192.168.1.1" {
		t.Errorf("gateway mismatch: got %q, want %q", gw.String(), "192.168.1.1")
	}
}

func TestParseProcNetARP_AndLookupMAC(t *testing.T) {
	arpData := strings.Join([]string{
		"IP address       HW type     Flags       HW address            Mask     Device",
		"192.168.1.10     0x1         0x2         AA:BB:CC:DD:EE:10     *        eth0",
		"192.168.1.25     0x1         0x0         00:00:00:00:00:00     *        eth0",
		"192.168.1.30     0x1         0x2         ff:ff:ff:ff:ff:ff     *        eth0",
		"172.17.0.2       0x1         0x2         02:42:ac:11:00:02     *        docker0",
	}, "\n")

	entries := parseProcNetARP(strings.NewReader(arpData))
	if len(entries) != 2 {
		t.Fatalf("expected 2 valid ARP entries, got %d: %+v", len(entries), entries)
	}

	arpPath := filepath.Join(t.TempDir(), "arp")
	if err := os.WriteFile(arpPath, []byte(arpData), 0600); err != nil {
		t.Fatalf("failed to write temp arp file: %v", err)
	}

	if got := LookupMACInARPFile(arpPath, "192.168.1.10"); got != "aa:bb:cc:dd:ee:10" {
		t.Errorf("got %q, want %q", got, "aa:bb:cc:dd:ee:10")
	}
	if got := LookupMACInARPFile(arpPath, "192.168.1.25"); got != "" {
		t.Errorf("expected empty MAC for incomplete entry, got %q", got)
	}
	if got := LookupMACInARPFile(filepath.Join(t.TempDir(), "missing"), "192.168.1.10"); got != "" {
		t.Errorf("expected empty MAC for missing file, got %q", got)
	}
}

func TestIsSafeCandidateIP(t *testing.T) {
	lan := makeTestLAN("eth0", "192.168.1.200", "192.168.1.1", "192.168.1.0/24")

	tests := []struct {
		ip   string
		want bool
	}{
		{"192.168.1.10", true},
		{"192.168.1.2", true},
		{"192.168.1.30", true},
		{"192.168.1.0", false},
		{"192.168.1.1", false},
		{"192.168.1.200", false},
		{"192.168.1.255", false},
		{"192.168.2.10", false},
		{"127.0.0.1", false},
		{"8.8.8.8", false},
		{"224.0.23.0", false},
		{"::1", false},
		{"invalid", false},
	}

	for _, tc := range tests {
		if got := isSafeCandidateIP(tc.ip, lan); got != tc.want {
			t.Errorf("isSafeCandidateIP(%q) = %v, want %v", tc.ip, got, tc.want)
		}
	}
}

func TestVerifyOmronCandidate_RealMockServer(t *testing.T) {
	tests := []struct {
		name     string
		response string
		wantErr  bool
	}{
		{
			name:     "valid omron cgi",
			response: buildValidOmronRawResponse("DEV001", "20260101"),
			wantErr:  false,
		},
		{
			name:     "html page rejected",
			response: "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\n<html><body>router {a&b&c&d&e&f&g&h}</body></html>",
			wantErr:  true,
		},
		{
			name:     "short ig0 rejected",
			response: "HTTP/1.1 200 OK\r\n\r\n{DEV001&0&20260101&1,2&1,2&1,2&1,2&1,2}",
			wantErr:  true,
		},
		{
			name:     "no braces rejected",
			response: "HTTP/1.1 404 Not Found\r\n\r\nnot found",
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("failed to listen: %v", err)
			}
			defer ln.Close()

			go func() {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				buf := make([]byte, 1024)
				_, _ = conn.Read(buf)
				_, _ = conn.Write([]byte(tc.response))
			}()

			host, port, _ := net.SplitHostPort(ln.Addr().String())
			err = verifyOmronCandidate(host, port, "DEV001", "20260101")
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestDiscover_Step0_ARPHit(t *testing.T) {
	arpData := strings.Join([]string{
		"IP address       HW type     Flags       HW address            Mask     Device",
		"192.168.1.12     0x1         0x2         AA:BB:CC:DD:EE:FF     *        docker0",
		"192.168.1.10     0x1         0x2         AA:BB:CC:DD:EE:FF     *        eth0",
	}, "\n")
	arpPath := filepath.Join(t.TempDir(), "arp")
	if err := os.WriteFile(arpPath, []byte(arpData), 0600); err != nil {
		t.Fatalf("failed to write arp file: %v", err)
	}

	dnsCalls := 0
	tcpProbes := 0
	var verifiedOrder []string

	d := &Discoverer{
		DeviceID:       "DEV001",
		KnownMAC:       "aa:bb:cc:dd:ee:ff",
		ProcNetARPPath: arpPath,
		DetectLANFunc: func() (*LANInfo, error) {
			return makeTestLAN("eth0", "192.168.1.200", "192.168.1.1", "192.168.1.0/24"), nil
		},
		LookupHostFunc: func(ctx context.Context, host string, gatewayIP net.IP) ([]string, error) {
			dnsCalls++
			return nil, errors.New("should not be called")
		},
		ProbeTCPFunc: func(ctx context.Context, addr string, timeout time.Duration) error {
			tcpProbes++
			return errors.New("should not be called")
		},
		VerifyFunc: func(ip string) error {
			verifiedOrder = append(verifiedOrder, ip)
			if ip == "192.168.1.10" {
				return nil
			}
			return errors.New("mismatch")
		},
		SleepFunc: func(time.Duration) {},
	}

	got, err := d.Discover(context.Background(), "20260101")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "192.168.1.10" {
		t.Errorf("got %q, want %q", got, "192.168.1.10")
	}
	if dnsCalls != 0 || tcpProbes != 0 {
		t.Errorf("expected 0 DNS calls and 0 TCP probes, got dns=%d tcp=%d", dnsCalls, tcpProbes)
	}
	if len(verifiedOrder) != 1 || verifiedOrder[0] != "192.168.1.10" {
		t.Errorf("expected physical iface IP to be verified first, got %v", verifiedOrder)
	}
}

func TestDiscover_Step1_DNSHit(t *testing.T) {
	tcpProbes := 0

	d := &Discoverer{
		DeviceID: "DEV001",
		Hostname: "solar-monitor",
		DetectLANFunc: func() (*LANInfo, error) {
			return makeTestLAN("eth0", "192.168.1.200", "192.168.1.1", "192.168.1.0/24"), nil
		},
		LookupHostFunc: func(ctx context.Context, host string, gatewayIP net.IP) ([]string, error) {
			if host != "solar-monitor" {
				t.Errorf("unexpected hostname: %q", host)
			}
			if gatewayIP.String() != "192.168.1.1" {
				t.Errorf("unexpected gatewayIP: %q", gatewayIP.String())
			}
			return []string{"192.168.1.1", "192.168.1.15"}, nil
		},
		ProbeTCPFunc: func(ctx context.Context, addr string, timeout time.Duration) error {
			tcpProbes++
			return errors.New("should not be called")
		},
		VerifyFunc: func(ip string) error {
			if ip == "192.168.1.15" {
				return nil
			}
			return fmt.Errorf("unexpected verify target: %s", ip)
		},
		SleepFunc: func(time.Duration) {},
	}

	got, err := d.Discover(context.Background(), "20260101")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "192.168.1.15" {
		t.Errorf("got %q, want %q", got, "192.168.1.15")
	}
	if tcpProbes != 0 {
		t.Errorf("expected 0 TCP probes on DNS hit, got %d", tcpProbes)
	}
}

func TestDiscover_Step2_SequentialTCPProbe(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var probed []string
	var sleepCalls int

	d := &Discoverer{
		DeviceID:      "DEV001",
		ScanMaxHost:   30,
		ProbeInterval: 100 * time.Millisecond,
		DetectLANFunc: func() (*LANInfo, error) {
			return makeTestLAN("eth0", "192.168.1.6", "192.168.1.1", "192.168.1.0/24"), nil
		},
		LookupHostFunc: func(ctx context.Context, host string, gatewayIP net.IP) ([]string, error) {
			return nil, errors.New("nxdomain")
		},
		ProbeTCPFunc: func(ctx context.Context, addr string, timeout time.Duration) error {
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}

			host, _, _ := net.SplitHostPort(addr)
			probed = append(probed, host)
			if host == "192.168.1.5" || host == "192.168.1.10" {
				return nil
			}
			return errors.New("connection refused")
		},
		VerifyFunc: func(ip string) error {
			if ip == "192.168.1.5" {
				return errors.New("non-omron web server")
			}
			if ip == "192.168.1.10" {
				return nil
			}
			return errors.New("mismatch")
		},
		SleepFunc: func(dur time.Duration) {
			sleepCalls++
		},
	}

	got, err := d.Discover(context.Background(), "20260101")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "192.168.1.10" {
		t.Errorf("got %q, want %q", got, "192.168.1.10")
	}
	if maxInFlight.Load() != 1 {
		t.Errorf("expected strictly sequential probing (max concurrency 1), got %d", maxInFlight.Load())
	}

	// .2, .3, .4, .5, (.6 skipped self), .7, .8, .9, .10 -> 8 probes total
	wantProbed := []string{
		"192.168.1.2", "192.168.1.3", "192.168.1.4", "192.168.1.5",
		"192.168.1.7", "192.168.1.8", "192.168.1.9", "192.168.1.10",
	}
	if strings.Join(probed, ",") != strings.Join(wantProbed, ",") {
		t.Errorf("probed hosts mismatch:\ngot:  %v\nwant: %v", probed, wantProbed)
	}
	if sleepCalls != len(wantProbed)-1 {
		t.Errorf("expected %d sleep calls between probes, got %d", len(wantProbed)-1, sleepCalls)
	}
}

func TestDiscover_Step2_RespectsMaxHost30(t *testing.T) {
	var probed []string

	d := &Discoverer{
		DeviceID:    "DEV001",
		ScanMaxHost: DefaultScanMaxHost,
		DetectLANFunc: func() (*LANInfo, error) {
			return makeTestLAN("eth0", "192.168.1.200", "192.168.1.1", "192.168.1.0/24"), nil
		},
		LookupHostFunc: func(ctx context.Context, host string, gatewayIP net.IP) ([]string, error) {
			return nil, errors.New("nxdomain")
		},
		ProbeTCPFunc: func(ctx context.Context, addr string, timeout time.Duration) error {
			host, _, _ := net.SplitHostPort(addr)
			probed = append(probed, host)
			return errors.New("timeout")
		},
		VerifyFunc: func(ip string) error {
			return errors.New("unreachable")
		},
		SleepFunc: func(time.Duration) {},
	}

	_, err := d.Discover(context.Background(), "20260101")
	if err == nil {
		t.Fatal("expected error when device is not found, got nil")
	}
	// .2 .. .30 = 29 hosts
	if len(probed) != 29 {
		t.Errorf("expected 29 probes (.2..30), got %d: %v", len(probed), probed)
	}
	if probed[0] != "192.168.1.2" || probed[len(probed)-1] != "192.168.1.30" {
		t.Errorf("unexpected probe bounds: first=%s last=%s", probed[0], probed[len(probed)-1])
	}
}

type fakeDiscoverer struct {
	calls int
	ip    string
	err   error
}

func (f *fakeDiscoverer) Discover(ctx context.Context, verifyDate string) (string, error) {
	f.calls++
	return f.ip, f.err
}

func TestOmronClient_FallbackAndAtMostOnceDiscovery(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	defer ln.Close()
	srvHost, srvPort, _ := net.SplitHostPort(ln.Addr().String())

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 1024)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte(buildValidOmronRawResponse("DEV001", "20260101")))
			}(conn)
		}
	}()

	// 1. Primary fails -> FallbackIP succeeds (0 discovery calls)
	t.Run("fallback ip succeeds without discovery", func(t *testing.T) {
		disc := &fakeDiscoverer{ip: srvHost}
		var verifiedIPs []string
		client := &OmronClient{
			IP:         "192.0.2.1",
			FallbackIP: srvHost,
			Port:       srvPort,
			DeviceID:   "DEV001",
			Discoverer: disc,
			OnVerifiedIP: func(ip string) {
				verifiedIPs = append(verifiedIPs, ip)
			},
		}

		records, err := client.FetchHourlyData("20260101")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(records) != 24 {
			t.Fatalf("expected 24 records, got %d", len(records))
		}
		if disc.calls != 0 {
			t.Errorf("expected 0 discovery calls, got %d", disc.calls)
		}
		if client.IP != srvHost || client.FallbackIP != "" {
			t.Errorf("expected client IP updated to %s with empty fallback, got IP=%s FallbackIP=%s", srvHost, client.IP, client.FallbackIP)
		}
		if len(verifiedIPs) != 1 || verifiedIPs[0] != srvHost {
			t.Errorf("expected OnVerifiedIP([%s]), got %v", srvHost, verifiedIPs)
		}
	})

	// 2. Discovery fails -> called at most once across multiple FetchHourlyData calls
	t.Run("discovery attempted at most once when failing", func(t *testing.T) {
		disc := &fakeDiscoverer{err: errors.New("not found")}
		client := &OmronClient{
			IP:         "192.0.2.1",
			Port:       srvPort,
			DeviceID:   "DEV001",
			Discoverer: disc,
		}

		if _, err := client.FetchHourlyData("20260101"); err == nil {
			t.Fatal("expected error on first fetch")
		}
		if _, err := client.FetchHourlyData("20260102"); err == nil {
			t.Fatal("expected error on second fetch")
		}
		if disc.calls != 1 {
			t.Errorf("expected discovery to run exactly once, got %d", disc.calls)
		}
	})

	// 3. Discovery succeeds -> switches IP and invokes OnVerifiedIP once
	t.Run("discovery succeeds and caches ip", func(t *testing.T) {
		disc := &fakeDiscoverer{ip: srvHost}
		var verifiedIPs []string
		client := &OmronClient{
			IP:         "192.0.2.1",
			Port:       srvPort,
			DeviceID:   "DEV001",
			Discoverer: disc,
			OnVerifiedIP: func(ip string) {
				verifiedIPs = append(verifiedIPs, ip)
			},
		}

		if _, err := client.FetchHourlyData("20260101"); err != nil {
			t.Fatalf("unexpected error on first fetch: %v", err)
		}
		if _, err := client.FetchHourlyData("20260102"); err != nil {
			t.Fatalf("unexpected error on second fetch: %v", err)
		}
		if disc.calls != 1 {
			t.Errorf("expected discovery called once, got %d", disc.calls)
		}
		if len(verifiedIPs) != 1 || verifiedIPs[0] != srvHost {
			t.Errorf("expected OnVerifiedIP called once with %s, got %v", srvHost, verifiedIPs)
		}
	})
}
