package env

import (
	"strings"
	"testing"
	"time"
)

func TestGetString(t *testing.T) {
	const key = "ONEPACE_TEST_STRING"
	tests := []struct {
		name     string
		set      bool
		val      string
		fallback string
		want     string
	}{
		{name: "unset", set: false, fallback: "default", want: "default"},
		{name: "empty", set: true, val: "", fallback: "default", want: "default"},
		{name: "valid", set: true, val: "custom", fallback: "default", want: "custom"},
		{name: "whitespace preserved", set: true, val: "  spaced  ", fallback: "default", want: "  spaced  "},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(key, tc.val)
			}
			if got := GetString(key, tc.fallback); got != tc.want {
				t.Fatalf("GetString(%q, %q) = %q, want %q", key, tc.fallback, got, tc.want)
			}
		})
	}
}

func TestGetInt(t *testing.T) {
	const key = "ONEPACE_TEST_INT"
	tests := []struct {
		name     string
		set      bool
		val      string
		fallback int
		want     int
	}{
		{name: "unset", set: false, fallback: 8080, want: 8080},
		{name: "empty", set: true, val: "", fallback: 8080, want: 8080},
		{name: "valid positive", set: true, val: "9090", fallback: 8080, want: 9090},
		{name: "valid negative", set: true, val: "-5", fallback: 8080, want: -5},
		{name: "valid zero", set: true, val: "0", fallback: 8080, want: 0},
		{name: "invalid alpha", set: true, val: "abc", fallback: 8080, want: 8080},
		{name: "invalid float", set: true, val: "12.3", fallback: 8080, want: 8080},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(key, tc.val)
			}
			if got := GetInt(key, tc.fallback); got != tc.want {
				t.Fatalf("GetInt(%q, %d) = %d, want %d", key, tc.fallback, got, tc.want)
			}
		})
	}
}

func TestGetBool(t *testing.T) {
	const key = "ONEPACE_TEST_BOOL"
	tests := []struct {
		name     string
		set      bool
		val      string
		fallback bool
		want     bool
	}{
		{name: "unset true", set: false, fallback: true, want: true},
		{name: "unset false", set: false, fallback: false, want: false},
		{name: "empty", set: true, val: "", fallback: true, want: true},
		{name: "valid true", set: true, val: "true", fallback: false, want: true},
		{name: "valid 1", set: true, val: "1", fallback: false, want: true},
		{name: "valid false", set: true, val: "false", fallback: true, want: false},
		{name: "valid 0", set: true, val: "0", fallback: true, want: false},
		{name: "invalid", set: true, val: "yes", fallback: true, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(key, tc.val)
			}
			if got := GetBool(key, tc.fallback); got != tc.want {
				t.Fatalf("GetBool(%q, %v) = %v, want %v", key, tc.fallback, got, tc.want)
			}
		})
	}
}

func TestGetDuration(t *testing.T) {
	const key = "ONEPACE_TEST_DURATION"
	tests := []struct {
		name     string
		set      bool
		val      string
		fallback time.Duration
		want     time.Duration
	}{
		{name: "unset", set: false, fallback: 5 * time.Minute, want: 5 * time.Minute},
		{name: "empty", set: true, val: "", fallback: 5 * time.Minute, want: 5 * time.Minute},
		{name: "valid seconds", set: true, val: "30s", fallback: 5 * time.Minute, want: 30 * time.Second},
		{name: "valid compound", set: true, val: "1m30s", fallback: 5 * time.Minute, want: 90 * time.Second},
		{name: "invalid", set: true, val: "5minutes", fallback: 5 * time.Minute, want: 5 * time.Minute},
		{name: "invalid bare number", set: true, val: "10", fallback: 5 * time.Minute, want: 5 * time.Minute},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(key, tc.val)
			}
			if got := GetDuration(key, tc.fallback); got != tc.want {
				t.Fatalf("GetDuration(%q, %v) = %v, want %v", key, tc.fallback, got, tc.want)
			}
		})
	}
}

func TestRequireString(t *testing.T) {
	const key = "ONEPACE_TEST_REQUIRED"
	tests := []struct {
		name    string
		set     bool
		val     string
		want    string
		wantErr bool
	}{
		{name: "unset", set: false, wantErr: true},
		{name: "empty", set: true, val: "", wantErr: true},
		{name: "whitespace only", set: true, val: "   \t\n ", wantErr: true},
		{name: "valid", set: true, val: "value", want: "value"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(key, tc.val)
			}
			got, err := RequireString(key)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("RequireString(%q) succeeded with %q, want error", key, got)
				}
				if !strings.Contains(err.Error(), key) {
					t.Fatalf("RequireString(%q) error = %q, want key name included", key, err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("RequireString(%q) unexpected error: %v", key, err)
			}
			if got != tc.want {
				t.Fatalf("RequireString(%q) = %q, want %q", key, got, tc.want)
			}
		})
	}
}
