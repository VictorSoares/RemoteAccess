package vdisplay

import "testing"

func TestClassify(t *testing.T) {
	cases := []struct {
		name     string
		n, w, h  int
		headless bool
	}{
		{"monitor fisico fullhd", 1, 1920, 1080, false},
		{"fallback 800x600", 1, 800, 600, true},
		{"sem displays", 0, 1920, 1080, true},
		{"1024x768 normal", 1, 1024, 768, false},
	}
	for _, c := range cases {
		if got := Classify(c.n, c.w, c.h).Headless; got != c.headless {
			t.Errorf("%s: headless=%v, esperado %v", c.name, got, c.headless)
		}
	}
}
