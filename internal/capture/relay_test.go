package capture

import (
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
)

type relayEOFConn struct {
	net.Conn
	readErr, shutdownErr error
}

func (c relayEOFConn) Read([]byte) (int, error) { return 0, c.readErr }
func (c relayEOFConn) CloseWrite() error        { return c.shutdownErr }
func (c relayEOFConn) Close() error             { return nil }

func TestRelayDisconnectAfterEOF(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		read, shutdown, want error
	}{
		{"already disconnected", io.EOF, &net.OpError{Op: "close", Err: syscall.ENOTCONN}, nil},
		{"read disconnected", syscall.ENOTCONN, nil, ErrTransfer},
		{"read reset", syscall.ECONNRESET, nil, ErrTransfer},
		{"shutdown failed", io.EOF, syscall.EPIPE, ErrTransfer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := relayEOFConn{readErr: tc.read}
			upstream := relayEOFConn{readErr: io.EOF, shutdownErr: tc.shutdown}
			if _, _, err := Relay(t.Context(), client, upstream, nil); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
