package engine

import "testing"

func TestFormatBytesSimple(t *testing.T) {
	const k = int64(1024)
	cases := []struct {
		in   int64
		want string
	}{
		{-1, "0 B"},
		{0, "0 B"},
		{1023, "1023 B"},
		{1024, "1.0 KB"},
		{1536, "1.5 KB"},
		{1024 * 1024, "1.0 MB"},
		{5*k*k + 512*k, "5.5 MB"},
		{1024 * 1024 * 1024, "1.0 GB"},
		{5 * k * k * k, "5.0 GB"},
		{2 * k * k * k * k, "2.0 TB"},
		{k * k * k * k * k, "1.0 PB"},
		{k * k * k * k * k * k, "1.0 EB"},
	}
	for _, tc := range cases {
		if got := formatBytesSimple(tc.in); got != tc.want {
			t.Errorf("formatBytesSimple(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
