package main

import (
	"testing"
	"time"
)

func TestSessionCleanupInterval(t *testing.T) {
	tests := []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{raw: "", want: time.Hour},
		{raw: "15m", want: 15 * time.Minute},
		{raw: "0", wantErr: true},
		{raw: "-1h", wantErr: true},
		{raw: "60", wantErr: true},
		{raw: "soon", wantErr: true},
	}

	for _, tt := range tests {
		t.Setenv("SessionCleanupInterval", tt.raw)
		got, err := sessionCleanupInterval()
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("SessionCleanupInterval=%q: got %v, %v", tt.raw, got, err)
		}
	}
}
