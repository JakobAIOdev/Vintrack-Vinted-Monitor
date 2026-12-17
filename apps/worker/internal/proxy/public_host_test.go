package proxy

import "testing"

func TestIsPublicProxyHost(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":           true,
		"1.2.3.4":           true,
		"2606:4700::1111":   true,
		"[2606:4700::1111]": true,
		"proxy.example.com": true,
		"10.0.0.1":          false,
		"127.0.0.1":         false,
		"169.254.169.254":   false,
		"100.64.0.1":        false,
		"192.168.1.1":       false,
		"172.16.0.1":        false,
		"0.0.0.0":           false,
		"198.51.100.1":      false,
		"203.0.113.9":       false,
		"192.0.2.1":         false,
		"198.18.0.1":        false,
		"240.0.0.1":         false,
		"224.0.0.1":         false,
		"::1":               false,
		"[::1]":             false,
		"::":                false,
		"[::ffff:10.0.0.1]": false,
		"::ffff:127.0.0.1":  false,
		"fd00::1":           false,
		"fe80::1":           false,
		"2001:db8::1":       false,
		"64:ff9b::a00:1":    false,
		"redis":             false,
		"postgres":          false,
		"localhost":         false,
		"LOCALHOST":         false,
		"db.internal":       false,
		"printer.local":     false,
		"router.lan":        false,
		"nas.home.arpa":     false,
		"app.localhost":     false,
		"":                  false,
		"[]":                false,
	}
	for host, want := range cases {
		if got := IsPublicProxyHost(host); got != want {
			t.Errorf("IsPublicProxyHost(%q) = %v, want %v", host, got, want)
		}
	}
}
