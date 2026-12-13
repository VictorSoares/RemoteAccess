// Package vdisplay detecta quando a máquina está "headless" (sem monitor físico, por exemplo
// HDMI desconectado da GPU) e o Windows cai no modo de fallback 800x600.
//
// Fase 1: somente detecção — nenhuma mudança é feita no sistema.
package vdisplay

import "fmt"

// FallbackMaxWidth/Height: modos até este tamanho são considerados o fallback do Windows.
const (
	FallbackMaxWidth  = 800
	FallbackMaxHeight = 600
)

// Status descreve o estado atual dos displays.
type Status struct {
	ActiveDisplays int  // displays com área de desktop ativa
	Width, Height  int  // resolução do desktop primário
	Headless       bool // sem monitor físico utilizável (modo fallback)
}

func (s Status) String() string {
	return fmt.Sprintf("displays=%d primario=%dx%d headless=%v", s.ActiveDisplays, s.Width, s.Height, s.Headless)
}

// Classify decide se o estado é headless a partir de números já coletados (testável sem Windows).
func Classify(activeDisplays, width, height int) Status {
	st := Status{ActiveDisplays: activeDisplays, Width: width, Height: height}
	st.Headless = activeDisplays <= 0 || (width <= FallbackMaxWidth && height <= FallbackMaxHeight)
	return st
}
