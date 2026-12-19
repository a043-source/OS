package tui

import (
	"io"
	"os"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// ConsoleMouseMsg is a mouse event read from the Linux console mouse device
// (/dev/input/mice). The text console itself never sends terminal mouse
// escape sequences, so the program reads the mouse directly there. On
// terminals with mouse reporting (SSH, xterm, Windows Terminal) the normal
// Bubble Tea mouse events are used instead.
type ConsoleMouseMsg struct {
	// Ready is sent once when the mouse device is open. The interface then
	// shows the pointer ball even before the first movement.
	Ready  bool
	DX, DY int  // relative movement in terminal cells
	Left   bool // left button is down after this packet
}

const (
	// Movement counts per terminal cell. The console font is 12x24 pixels, so
	// the vertical step is larger to keep the pointer speed natural.
	consoleMouseCellX = 8
	consoleMouseCellY = 16
)

// WatchConsoleMouse reads /dev/input/mice (PS/2 protocol: three bytes per
// packet) and reports movements and left clicks through send. If the device
// is not available it retries quietly in the background, so a mouse that is
// plugged in later also works.
func WatchConsoleMouse(send func(tea.Msg)) {
	announced := false
	for {
		f, err := os.Open("/dev/input/mice")
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		if !announced {
			send(ConsoleMouseMsg{Ready: true})
			announced = true
		}
		readConsoleMouse(f, send)
		_ = f.Close()
		time.Sleep(500 * time.Millisecond)
	}
}

// readConsoleMouse decodes PS/2 mouse packets from r until a read fails.
// Packet layout: byte 0 has the button bits, the X/Y sign bits and the sync
// bit (0x08); byte 1 is the X delta and byte 2 the Y delta (signed 8 bit).
func readConsoleMouse(r io.Reader, send func(tea.Msg)) {
	const (
		syncBit  = 0x08
		leftBit  = 0x01
		xSignBit = 0x10
		ySignBit = 0x20
	)
	var (
		pkt        [3]byte
		accX, accY int
		left       bool
	)
	for {
		if _, err := io.ReadFull(r, pkt[:]); err != nil {
			return
		}
		if pkt[0]&syncBit == 0 {
			continue // not the start of a packet
		}
		dx := int(pkt[1])
		dy := int(pkt[2])
		if pkt[0]&xSignBit != 0 {
			dx -= 256
		}
		if pkt[0]&ySignBit != 0 {
			dy -= 256
		}
		// Mouse Y grows upward, terminal rows grow downward.
		accX += dx
		accY -= dy
		stepX := accX / consoleMouseCellX
		accX -= stepX * consoleMouseCellX
		stepY := accY / consoleMouseCellY
		accY -= stepY * consoleMouseCellY
		nowLeft := pkt[0]&leftBit != 0
		if stepX != 0 || stepY != 0 || nowLeft != left {
			send(ConsoleMouseMsg{DX: stepX, DY: stepY, Left: nowLeft})
			left = nowLeft
		}
	}
}
