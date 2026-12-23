//go:build linux

package capture

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"sync"

	"github.com/kbinani/screenshot"
)

// DXGICapturer implements fast X11 screen capture on Linux using XShm via kbinani/screenshot.
// Kept with the same type name as Windows so internal/webrtc/host.go works uniformly.
type DXGICapturer struct {
	mu           sync.Mutex
	displayIndex int
	bounds       image.Rectangle
	quality      int
	buf          bytes.Buffer
}

// GetNumDisplays returns the number of active X11 displays.
func GetNumDisplays() int {
	n := screenshot.NumActiveDisplays()
	if n < 1 {
		return 1
	}
	return n
}

// GetActiveCursorType returns the cursor shape identifier.
func GetActiveCursorType() string {
	return "default"
}

func resolveLinuxDisplayBounds(index int) (image.Rectangle, error) {
	n := screenshot.NumActiveDisplays()
	if n <= 0 {
		return image.Rectangle{}, fmt.Errorf("nenhum monitor X11 ativo encontrado (verifique a variável DISPLAY)")
	}
	if index == -1 {
		var combined image.Rectangle
		for i := 0; i < n; i++ {
			b := screenshot.GetDisplayBounds(i)
			if i == 0 {
				combined = b
			} else {
				combined = combined.Union(b)
			}
		}
		return combined, nil
	}
	if index < 0 || index >= n {
		index = 0
	}
	return screenshot.GetDisplayBounds(index), nil
}

// NewFastCapturer initializes the X11 capturer for the requested display index (-1 for all displays).
func NewFastCapturer(displayIndex int) (*DXGICapturer, error) {
	bounds, err := resolveLinuxDisplayBounds(displayIndex)
	if err != nil {
		return nil, err
	}
	return &DXGICapturer{
		displayIndex: displayIndex,
		bounds:       bounds,
		quality:      55,
	}, nil
}

// SetQuality sets the JPEG encoding quality (10-100).
func (c *DXGICapturer) SetQuality(q int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if q < 10 {
		q = 10
	} else if q > 100 {
		q = 100
	}
	c.quality = q
}

// SetDisplayIndex switches the active capture display (-1 for combined panoramic view).
func (c *DXGICapturer) SetDisplayIndex(index int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	bounds, err := resolveLinuxDisplayBounds(index)
	if err != nil {
		return err
	}
	c.displayIndex = index
	c.bounds = bounds
	return nil
}

// GetResolution returns the width and height of the current capture area.
func (c *DXGICapturer) GetResolution() (int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bounds.Dx(), c.bounds.Dy()
}

// GetBounds returns the X11 virtual screen rectangle for the current display selection.
func (c *DXGICapturer) GetBounds() image.Rectangle {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bounds
}

// CaptureFrame captures the current X11 display region and returns JPEG bytes.
func (c *DXGICapturer) CaptureFrame() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	img, err := screenshot.CaptureRect(c.bounds)
	if err != nil {
		// Display resolution may have changed (e.g. LightDM -> desktop login); refresh bounds and retry once.
		if refreshed, bErr := resolveLinuxDisplayBounds(c.displayIndex); bErr == nil {
			c.bounds = refreshed
			img, err = screenshot.CaptureRect(c.bounds)
		}
		if err != nil {
			return nil, err
		}
	}

	c.buf.Reset()
	if err := jpeg.Encode(&c.buf, img, &jpeg.Options{Quality: c.quality}); err != nil {
		return nil, err
	}

	out := make([]byte, c.buf.Len())
	copy(out, c.buf.Bytes())
	return out, nil
}
