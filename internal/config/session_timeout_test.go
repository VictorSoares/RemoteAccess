package config

import (
	"testing"
	"time"
)

func TestSessionTimeoutFor(t *testing.T) {
	cases := []struct {
		in   int
		want time.Duration
	}{
		{0, DefaultSessionTimeout},
		{5, 5 * time.Minute},
		{-1, 0},
	}
	for _, c := range cases {
		if got := SessionTimeoutFor(c.in); got != c.want {
			t.Errorf("SessionTimeoutFor(%d) = %v, esperado %v", c.in, got, c.want)
		}
	}
}
