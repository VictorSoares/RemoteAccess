//go:build !windows && !linux

package capture

import (
	"fmt"
	"image"
)

type DXGICapturer struct{}

func GetNumDisplays() int {
	return 1
}

func GetActiveCursorType() string {
	return "default"
}

func NewFastCapturer(displayIndex int) (*DXGICapturer, error) {
	return nil, fmt.Errorf("screen capture not implemented on this OS")
}

func (c *DXGICapturer) SetQuality(q int)                {}
func (c *DXGICapturer) SetDisplayIndex(index int) error { return nil }
func (c *DXGICapturer) CaptureFrame() ([]byte, error)   { return nil, fmt.Errorf("unsupported") }
func (c *DXGICapturer) GetResolution() (int, int)       { return 1920, 1080 }
func (c *DXGICapturer) GetBounds() image.Rectangle      { return image.Rect(0, 0, 1920, 1080) }
