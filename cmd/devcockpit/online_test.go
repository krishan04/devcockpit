package main

import "testing"

func TestExtractTryCloudflareURL(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{
			name: "standard cloudflared banner line",
			line: "2026-12-06T08:00:00Z INF |  https://quiet-river-4821.trycloudflare.com                             |",
			want: "https://quiet-river-4821.trycloudflare.com",
		},
		{
			name: "plain url",
			line: "https://abc-123-xyz.trycloudflare.com",
			want: "https://abc-123-xyz.trycloudflare.com",
		},
		{
			name: "unrelated url ignored",
			line: "INF Requesting new quick Tunnel on trycloudflare.com...",
			want: "",
		},
		{
			name: "other https url ignored",
			line: "https://example.com/foo",
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := extractTryCloudflareURL(tc.line)
			if got != tc.want {
				t.Fatalf("extractTryCloudflareURL(%q) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}
