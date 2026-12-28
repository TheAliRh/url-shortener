package main

import "testing"

func TestParseCacheDB(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    int
		wantErr bool
	}{
		{name: "empty defaults to 0", raw: "", want: 0},
		{name: "zero", raw: "0", want: 0},
		{name: "one", raw: "1", want: 1},
		{name: "multiple digits", raw: "15", want: 15},
		{name: "not a number", raw: "abc", wantErr: true},
		{name: "negative", raw: "-1", wantErr: true},
		{name: "decimal", raw: "1.5", wantErr: true},
		{name: "leading space", raw: " 1", wantErr: true},
		{name: "overflow", raw: "99999999999999999999", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseCacheDB(tt.raw)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseCacheDB(%q) error = %v, wantErr %v", tt.raw, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("parseCacheDB(%q) = %d, want %d", tt.raw, got, tt.want)
			}
		})
	}
}
