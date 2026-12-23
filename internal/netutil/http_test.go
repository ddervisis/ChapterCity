package netutil_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/ddervisis/ChapterCity/internal/netutil"
)

func TestValidateDialAddr(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		policy    netutil.Policy
		ip        string
		wantBlock bool
	}{
		{name: "public allows public ipv4", policy: netutil.PolicyPublic, ip: "1.1.1.1", wantBlock: false},
		{name: "public allows public ipv6", policy: netutil.PolicyPublic, ip: "2606:4700:4700::1111", wantBlock: false},
		{name: "public blocks loopback", policy: netutil.PolicyPublic, ip: "127.0.0.1", wantBlock: true},
		{name: "public blocks mapped loopback", policy: netutil.PolicyPublic, ip: "::ffff:127.0.0.1", wantBlock: true},
		{name: "public blocks rfc1918", policy: netutil.PolicyPublic, ip: "192.168.1.50", wantBlock: true},
		{name: "public blocks docker bridge", policy: netutil.PolicyPublic, ip: "172.18.0.2", wantBlock: true},
		{name: "public blocks aws imds", policy: netutil.PolicyPublic, ip: "169.254.169.254", wantBlock: true},
		{name: "public blocks ipv6 imds", policy: netutil.PolicyPublic, ip: "fd00:ec2::254", wantBlock: true},

		{name: "local allows loopback", policy: netutil.PolicyLocalIntegration, ip: "127.0.0.1", wantBlock: false},
		{name: "local allows rfc1918", policy: netutil.PolicyLocalIntegration, ip: "192.168.1.50", wantBlock: false},
		{name: "local allows docker bridge", policy: netutil.PolicyLocalIntegration, ip: "172.18.0.2", wantBlock: false},
		{name: "local allows public ip", policy: netutil.PolicyLocalIntegration, ip: "1.1.1.1", wantBlock: false},
		{name: "local blocks aws imds", policy: netutil.PolicyLocalIntegration, ip: "169.254.169.254", wantBlock: true},
		{name: "local blocks mapped imds", policy: netutil.PolicyLocalIntegration, ip: "::ffff:169.254.169.254", wantBlock: true},
		{name: "local blocks ecs metadata", policy: netutil.PolicyLocalIntegration, ip: "169.254.170.2", wantBlock: true},
		{name: "local blocks ipv6 imds", policy: netutil.PolicyLocalIntegration, ip: "fd00:ec2::254", wantBlock: true},
		{name: "local blocks unspecified", policy: netutil.PolicyLocalIntegration, ip: "0.0.0.0", wantBlock: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			addr := netip.MustParseAddr(tc.ip)
			err := netutil.ValidateDialAddr(tc.policy, addr)
			if tc.wantBlock && !errors.Is(err, netutil.ErrBlockedIP) {
				t.Fatalf("ValidateDialAddr(%v, %s) = %v, want ErrBlockedIP", tc.policy, tc.ip, err)
			}
			if !tc.wantBlock && err != nil {
				t.Fatalf("ValidateDialAddr(%v, %s) unexpected error: %v", tc.policy, tc.ip, err)
			}
		})
	}
}

func TestHTTPClientsEnforceDialerSSRFPolicy(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	publicClient := netutil.NewPublicHTTPClient(2 * time.Second)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := publicClient.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, netutil.ErrBlockedIP) {
		t.Fatalf("publicClient.Do(loopback) err = %v, want ErrBlockedIP", err)
	}

	localClient := netutil.NewLocalIntegrationHTTPClient(2 * time.Second)
	req2, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp2, err := localClient.Do(req2)
	if err != nil {
		t.Fatalf("localClient.Do(loopback) unexpected error: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()

	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("localClient status = %d, want 200", resp2.StatusCode)
	}
}
