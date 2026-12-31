package main

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestServerAddress(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		port    string
		want    string
		wantErr bool
	}{
		{name: "hostname", host: "localhost", port: "8080", want: "localhost:8080"},
		{name: "all interfaces", host: "", port: "8080", want: ":8080"},
		{name: "IPv6", host: "::1", port: "8080", want: "[::1]:8080"},
		{name: "lowest port", host: "localhost", port: "1", want: "localhost:1"},
		{name: "highest port", host: "localhost", port: "65535", want: "localhost:65535"},
		{name: "empty", port: "", wantErr: true},
		{name: "not a number", port: "abc", wantErr: true},
		{name: "zero", port: "0", wantErr: true},
		{name: "negative", port: "-1", wantErr: true},
		{name: "plus sign", port: "+80", wantErr: true},
		{name: "decimal", port: "80.5", wantErr: true},
		{name: "surrounding space", port: " 80 ", wantErr: true},
		{name: "too high", port: "65536", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := serverAddress(tt.host, tt.port)
			if (err != nil) != tt.wantErr {
				t.Fatalf("serverAddress(%q, %q) error = %v, wantErr %v", tt.host, tt.port, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("serverAddress(%q, %q) = %q, want %q", tt.host, tt.port, got, tt.want)
			}
		})
	}
}

func TestServerAddressFromEnv(t *testing.T) {
	tests := []struct {
		name    string
		host    string
		port    string
		want    string
		wantErr bool
	}{
		{name: "reads HOST and PORT", host: "127.0.0.1", port: "9090", want: "127.0.0.1:9090"},
		{name: "IPv6", host: "::1", port: "9090", want: "[::1]:9090"},
		{name: "no HOST means all interfaces", port: "9090", want: ":9090"},
		{name: "missing PORT", host: "localhost", wantErr: true},
		{name: "invalid PORT", host: "localhost", port: "abc", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// An empty value is treated the same as an unset one.
			t.Setenv("HOST", tt.host)
			t.Setenv("PORT", tt.port)

			got, err := serverAddressFromEnv()
			if (err != nil) != tt.wantErr {
				t.Fatalf("serverAddressFromEnv() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("serverAddressFromEnv() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTrustedProxies(t *testing.T) {
	for proxies, want := range map[string]string{"": "10.0.0.5", "10.0.0.0/8,192.168.0.0/16": "203.0.113.9"} {
		t.Setenv("TrustedProxies", proxies)
		r := newRouter()
		var got string
		r.NoRoute(func(c *gin.Context) { got = c.ClientIP() })

		req := httptest.NewRequest("GET", "/no/such/route", nil)
		req.RemoteAddr = "10.0.0.5:1234"
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		r.ServeHTTP(httptest.NewRecorder(), req)

		if got != want {
			t.Errorf("TrustedProxies=%q: client IP %q, want %q", proxies, got, want)
		}
	}
}
