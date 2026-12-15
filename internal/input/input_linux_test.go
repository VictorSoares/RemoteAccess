//go:build linux

package input

import (
	"testing"

	"github.com/jezek/xgb/xproto"
)

func TestDomToX11Keysym(t *testing.T) {
	tests := []struct {
		key  string
		code string
		want xproto.Keysym
	}{
		{"c", "KeyC", 'c'},
		{"A", "KeyA", 'a'},
		{"5", "Digit5", '5'},
		{"Enter", "Enter", 0xFF0D},
		{"Tab", "Tab", 0xFF09},
		{"Escape", "Escape", 0xFF1B},
		{"ArrowUp", "ArrowUp", 0xFF52},
		{"á", "", 0x00E1},
		{"€", "", 0x010020AC},
	}

	for _, tc := range tests {
		got := domToX11Keysym(tc.key, tc.code)
		if got != tc.want {
			t.Errorf("domToX11Keysym(%q, %q) = 0x%x, want 0x%x", tc.key, tc.code, got, tc.want)
		}
	}
}

func TestMapMouseButton(t *testing.T) {
	if got := mapMouseButton(0); got != 1 {
		t.Errorf("button 0 = %d, want 1", got)
	}
	if got := mapMouseButton(1); got != 2 {
		t.Errorf("button 1 = %d, want 2", got)
	}
	if got := mapMouseButton(2); got != 3 {
		t.Errorf("button 2 = %d, want 3", got)
	}
	if got := mapMouseButton(99); got != 0 {
		t.Errorf("button 99 = %d, want 0", got)
	}
}
