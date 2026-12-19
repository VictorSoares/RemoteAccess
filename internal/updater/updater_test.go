package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestBaseHTTPURLFromSignaling(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"wss://remoteaccess-ltwx.onrender.com/ws", "https://remoteaccess-ltwx.onrender.com"},
		{"ws://localhost:8080/ws", "http://localhost:8080"},
		{"https://example.com/ws?foo=1", "https://example.com"},
		{"", ""},
		{"ftp://invalid.local", ""},
	}
	for _, tc := range tests {
		if got := BaseHTTPURLFromSignaling(tc.in); got != tc.want {
			t.Errorf("BaseHTTPURLFromSignaling(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFileSHA256(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "sample.bin")
	data := []byte("remoteaccess-updater-check")
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		t.Fatalf("write temp: %v", err)
	}
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:])
	got, err := fileSHA256(tmp)
	if err != nil {
		t.Fatalf("fileSHA256 failed: %v", err)
	}
	if got != want {
		t.Errorf("fileSHA256 = %q, want %q", got, want)
	}
}
