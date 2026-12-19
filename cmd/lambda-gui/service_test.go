package main

import (
	"context"
	"errors"
	"testing"
)

func TestIsDialogCancelled(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"wails cancel", errors.New("cancelled by user"), true},
		{"american spelling", errors.New("canceled by user"), true},
		{"context canceled", context.Canceled, true},
		{"wrapped cancel", errors.Join(errors.New("dialog failed"), context.Canceled), true},
		{"chinese cancel", errors.New("用户取消选择"), true},
		{"real failure", errors.New("permission denied"), false},
		{"deadline", context.DeadlineExceeded, false},
	}
	for _, tc := range cases {
		if got := isDialogCancelled(tc.err); got != tc.want {
			t.Errorf("%s: isDialogCancelled(%v) = %v, want %v", tc.name, tc.err, got, tc.want)
		}
	}
}
