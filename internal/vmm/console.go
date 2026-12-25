package vmm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// ConsoleExitByte (Ctrl+]) leaves the VM console view and returns to the
// module screen.
const ConsoleExitByte = 0x1d

// AttachConsole connects to the serial console socket of a VM and copies data
// between the socket and in/out until exitByte is typed, the remote side
// closes or ctx ends. When in is a terminal it is switched to raw mode for the
// duration of the session.
func AttachConsole(ctx context.Context, socketPath string, in io.Reader, out io.Writer, exitByte byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if in == nil || out == nil {
		return errors.New("standard input and output are required")
	}
	conn, err := net.DialTimeout("unix", socketPath, 5*time.Second)
	if err != nil {
		return fmt.Errorf("the VM console is not available: %w", err)
	}
	defer conn.Close()

	if f, ok := in.(*os.File); ok {
		if restore, rerr := makeRaw(int(f.Fd())); rerr == nil {
			defer restore()
		}
	}

	remoteDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(out, conn)
		remoteDone <- err
	}()

	input := make(chan byte)
	readErr := make(chan error, 1)
	go func() {
		var b [1]byte
		for {
			n, err := in.Read(b[:])
			if n > 0 {
				select {
				case input <- b[0]:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				readErr <- err
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-remoteDone:
			return nil
		case err := <-readErr:
			if err == nil || errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case b := <-input:
			if b == exitByte {
				return nil
			}
			if _, err := conn.Write([]byte{b}); err != nil {
				return nil
			}
		}
	}
}
