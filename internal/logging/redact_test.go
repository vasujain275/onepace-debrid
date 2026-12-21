package logging

import "testing"

func TestRedactURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "play route",
			raw:  "/c/tok/play/RO_1",
			want: "/c/[REDACTED]/play/RO_1",
		},
		{
			name: "manifest route",
			raw:  "/c/tok/manifest.json",
			want: "/c/[REDACTED]/manifest.json",
		},
		{
			name: "token root",
			raw:  "/c/tok",
			want: "/c/[REDACTED]",
		},
		{
			name: "token trailing slash",
			raw:  "/c/tok/",
			want: "/c/[REDACTED]/",
		},
		{
			name: "full URL with token and query",
			raw:  "https://onepace.example.com/c/v1e.abc.def/manifest.json?token=secret&foo=bar",
			want: "https://onepace.example.com/c/[REDACTED]/manifest.json",
		},
		{
			name: "bare path unchanged",
			raw:  "/healthz",
			want: "/healthz",
		},
		{
			name: "bare path with query stripped",
			raw:  "/stream/series/onepace.json?token=secret",
			want: "/stream/series/onepace.json",
		},
		{
			name: "play route with query stripped",
			raw:  "/c/tok/play/RO_1?variant=regular&token=secret",
			want: "/c/[REDACTED]/play/RO_1",
		},
		{
			name: "fragment stripped",
			raw:  "/c/tok/configure#secret",
			want: "/c/[REDACTED]/configure",
		},
		{
			name: "catalog route not mistaken for /c/",
			raw:  "/catalog/series/seriesCatalog.json",
			want: "/catalog/series/seriesCatalog.json",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactURL(tc.raw); got != tc.want {
				t.Fatalf("RedactURL(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestRedactAuth(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "bearer header value",
			in:   "Authorization: Bearer abc123",
			want: "Authorization: Bearer [REDACTED]",
		},
		{
			name: "token query param",
			in:   "request failed: https://api.torbox.app/dl?token=xyz987&id=1",
			want: "request failed: https://api.torbox.app/dl?token=[REDACTED]&id=1",
		},
		{
			name: "both bearer and token",
			in:   "Bearer secret1; token=secret2",
			want: "Bearer [REDACTED]; token=[REDACTED]",
		},
		{
			name: "clean string",
			in:   "upstream timeout after 10s",
			want: "upstream timeout after 10s",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := RedactAuth(tc.in); got != tc.want {
				t.Fatalf("RedactAuth(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
