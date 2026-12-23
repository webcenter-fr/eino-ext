package egress

import (
	"context"
	"net"
	"testing"

	"emperror.dev/errors"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPolicy_Allows_DefaultDeny(t *testing.T) {
	pol := &Policy{DefaultDeny: true}
	require.NoError(t, pol.compile())

	tests := []struct {
		name    string
		host    string
		ip      net.IP
		wantErr bool
	}{
		{
			name:    "public IP denied by default",
			host:    "google.com",
			ip:      net.ParseIP("142.250.80.46"),
			wantErr: true,
		},
		{
			name:    "RFC1918 denied by default",
			host:    "internal.local",
			ip:      net.ParseIP("10.0.0.5"),
			wantErr: true,
		},
		{
			name:    "link-local denied by default",
			host:    "169.254.169.254",
			ip:      net.ParseIP("169.254.169.254"),
			wantErr: true,
		},
		{
			name:    "loopback denied by default",
			host:    "localhost",
			ip:      net.ParseIP("127.0.0.1"),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := pol.Allows(tt.host, tt.ip)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestPolicy_Allows_AllowLocalNetwork(t *testing.T) {
	pol := &Policy{DefaultDeny: true, AllowLocalNetwork: true}
	require.NoError(t, pol.compile())

	tests := []struct {
		name string
		host string
		ip   net.IP
	}{
		{name: "RFC1918 allowed", host: "internal", ip: net.ParseIP("10.0.0.5")},
		{name: "RFC1918 172.16", host: "internal", ip: net.ParseIP("172.16.0.1")},
		{name: "RFC1918 192.168", host: "internal", ip: net.ParseIP("192.168.1.1")},
		{name: "link-local allowed", host: "169.254.1.1", ip: net.ParseIP("169.254.1.1")},
		{name: "cloud metadata allowed", host: "169.254.169.254", ip: net.ParseIP("169.254.169.254")},
		{name: "loopback allowed", host: "localhost", ip: net.ParseIP("127.0.0.1")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := pol.Allows(tt.host, tt.ip)
			assert.NoError(t, err)
		})
	}

	t.Run("public IP still denied with AllowLocalNetwork", func(t *testing.T) {
		err := pol.Allows("google.com", net.ParseIP("142.250.80.46"))
		assert.Error(t, err)
	})
}

func TestPolicy_Allows_Allowlist(t *testing.T) {
	pol := &Policy{
		DefaultDeny: true,
		AllowHosts:  []string{"registry.npmjs.org", "proxy.golang.org"},
		AllowCIDRs:  []string{"140.82.112.0/20"},
	}
	require.NoError(t, pol.compile())

	tests := []struct {
		name    string
		host    string
		ip      net.IP
		wantErr bool
	}{
		{
			name:    "allowed host exact match",
			host:    "registry.npmjs.org",
			ip:      net.ParseIP("104.16.27.34"),
			wantErr: false,
		},
		{
			name:    "allowed host case insensitive",
			host:    "REGISTRY.NPMJS.ORG",
			ip:      net.ParseIP("104.16.27.34"),
			wantErr: false,
		},
		{
			name:    "allowed CIDR match",
			host:    "github.com",
			ip:      net.ParseIP("140.82.118.4"),
			wantErr: false,
		},
		{
			name:    "unlisted host denied",
			host:    "evil.com",
			ip:      net.ParseIP("93.184.216.34"),
			wantErr: true,
		},
		{
			name:    "CIDR mismatch denied",
			host:    "google.com",
			ip:      net.ParseIP("142.250.80.46"),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := pol.Allows(tt.host, tt.ip)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestPolicy_Allows_NonDefaultDeny(t *testing.T) {
	pol := &Policy{DefaultDeny: false}
	require.NoError(t, pol.compile())

	err := pol.Allows("google.com", net.ParseIP("142.250.80.46"))
	assert.NoError(t, err)
}

func TestPolicy_CloudMetadataDenied(t *testing.T) {
	pol := &Policy{DefaultDeny: true}
	require.NoError(t, pol.compile())

	err := pol.Allows("169.254.169.254", net.ParseIP("169.254.169.254"))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "cloud metadata")
}

func TestPolicy_Allows_IPv6AndSpecialRanges(t *testing.T) {
	ips := []struct {
		name string
		ip   string
	}{
		{name: "IPv6 ULA", ip: "fd00::1"},
		{name: "IPv6 link-local", ip: "fe80::1"},
		{name: "IPv6 link-local multicast", ip: "ff02::1"},
		{name: "IPv6 loopback", ip: "::1"},
		{name: "IPv4-mapped private", ip: "::ffff:10.0.0.5"},
		{name: "IPv4-mapped metadata", ip: "::ffff:169.254.169.254"},
		{name: "IPv4 unspecified", ip: "0.0.0.0"},
		{name: "IPv6 unspecified", ip: "::"},
		{name: "CGNAT", ip: "100.64.0.1"},
		{name: "IPv6 metadata", ip: "fd00:ec2::254"},
	}

	for _, tt := range ips {
		t.Run(tt.name+" denied", func(t *testing.T) {
			pol := &Policy{DefaultDeny: true, AllowHosts: []string{"evil.test"}}
			require.NoError(t, pol.compile())
			assert.Error(t, pol.Allows("evil.test", net.ParseIP(tt.ip)))
		})

		t.Run(tt.name+" allowed with AllowLocalNetwork", func(t *testing.T) {
			pol := &Policy{DefaultDeny: true, AllowLocalNetwork: true, AllowHosts: []string{"evil.test"}}
			require.NoError(t, pol.compile())
			assert.NoError(t, pol.Allows("evil.test", net.ParseIP(tt.ip)))
		})
	}
}

func TestPolicy_Allows_NilIP(t *testing.T) {
	pol := &Policy{DefaultDeny: true}
	require.NoError(t, pol.compile())

	assert.Error(t, pol.Allows("example.com", nil))
	assert.Error(t, pol.Allows("example.com", net.IP{}))
}

func TestPolicy_ProxyEnv(t *testing.T) {
	pol := &Policy{DefaultDeny: true}
	want := map[string]string{
		"HTTP_PROXY":  "http://eino-egress:3128",
		"HTTPS_PROXY": "http://eino-egress:3128",
		"http_proxy":  "http://eino-egress:3128",
		"https_proxy": "http://eino-egress:3128",
		"NO_PROXY":    defaultNoProxy,
		"no_proxy":    defaultNoProxy,
	}

	assert.Equal(t, want, pol.ProxyEnv("http://eino-egress:3128"))
	assert.Contains(t, want["NO_PROXY"], "eino-egress")
	assert.Contains(t, want["NO_PROXY"], "127.0.0.1")
	assert.Contains(t, want["NO_PROXY"], "::1")

	pol.AllowLocalNetwork = true
	assert.Equal(t, want, pol.ProxyEnv("http://eino-egress:3128"))
}

func TestPolicy_ProxyEnv_NoCIDREntries(t *testing.T) {
	pol := &Policy{DefaultDeny: true, AllowLocalNetwork: true}
	assert.NotContains(t, pol.ProxyEnv("http://eino-egress:3128")["NO_PROXY"], "/")
}

func TestIsBlockedIP(t *testing.T) {
	t.Parallel()

	blocked := []string{
		"0.0.0.0",
		"::",
		"127.0.0.1",
		"::1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"fe80::1",
		"fd00::1",
		"fd00:ec2::254",
		"100.64.0.1",
		"198.18.0.1",
		"192.0.0.9",
		"192.0.2.1",
		"198.51.100.1",
		"203.0.113.1",
		"224.0.0.1",
		"240.0.0.1",
		"255.255.255.255",
		"ff02::1",
		"::ffff:127.0.0.1",
	}
	for _, raw := range blocked {
		t.Run(raw+" blocked", func(t *testing.T) {
			t.Parallel()
			assert.True(t, IsBlockedIP(net.ParseIP(raw)), "%s must be blocked", raw)
		})
	}

	allowed := []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "::ffff:8.8.8.8"}
	for _, raw := range allowed {
		t.Run(raw+" allowed", func(t *testing.T) {
			t.Parallel()
			assert.False(t, IsBlockedIP(net.ParseIP(raw)), "%s must not be blocked", raw)
		})
	}

	assert.False(t, IsBlockedIP(nil), "nil is not classified")
}

func TestResolveAndValidateHostFunc(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("empty host", func(t *testing.T) {
		t.Parallel()
		_, err := ResolveAndValidateHostFunc(ctx, func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("8.8.8.8")}, nil
		}, "  ")
		require.Error(t, err)
	})

	t.Run("resolution failure", func(t *testing.T) {
		t.Parallel()
		_, err := ResolveAndValidateHostFunc(ctx, func(context.Context, string) ([]net.IP, error) {
			return nil, errors.New("no such host")
		}, "example.com")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "DNS resolution failed")
	})

	t.Run("no answers", func(t *testing.T) {
		t.Parallel()
		_, err := ResolveAndValidateHostFunc(ctx, func(context.Context, string) ([]net.IP, error) {
			return nil, nil
		}, "example.com")
		require.Error(t, err)
	})

	t.Run("all public accepted", func(t *testing.T) {
		t.Parallel()
		ips, err := ResolveAndValidateHostFunc(ctx, func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("1.1.1.1")}, nil
		}, "example.com")
		require.NoError(t, err)
		assert.Len(t, ips, 2)
	})

	t.Run("mixed public and private fails closed", func(t *testing.T) {
		t.Parallel()
		_, err := ResolveAndValidateHostFunc(ctx, func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("169.254.169.254")}, nil
		}, "rebind.example")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "blocked IP")
	})

	t.Run("private only fails", func(t *testing.T) {
		t.Parallel()
		_, err := ResolveAndValidateHostFunc(ctx, func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("10.0.0.5")}, nil
		}, "internal.example")
		require.Error(t, err)
	})
}
