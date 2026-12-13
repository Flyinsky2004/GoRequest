package capture

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"syscall"
	"time"
)

func closeWrite(conn net.Conn) error {
	if c, ok := conn.(interface{ CloseWrite() error }); ok {
		return c.CloseWrite()
	}
	return nil
}

type relayProgressReader struct {
	r       io.Reader
	upload  bool
	onBytes func(up, down int64)
	inspect func([]byte)
}

func (p *relayProgressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 && n <= len(b) && p.inspect != nil {
		p.inspect(b[:n])
	}
	if n > 0 && p.onBytes != nil {
		if p.upload {
			p.onBytes(int64(n), 0)
		} else {
			p.onBytes(0, int64(n))
		}
	}
	return n, err
}

// Relay owns both connections. clientReader is the reader returned by
// Hijack, or nil for raw TCP. Allow a half-closed peer to receive its reply.
func Relay(ctx context.Context, client, upstream net.Conn, clientReader *bufio.Reader) (up, down int64, err error) {
	return relayProgress(ctx, client, upstream, clientReader, nil)
}

func relayProgress(ctx context.Context, client, upstream net.Conn, clientReader *bufio.Reader, onBytes func(up, down int64)) (up, down int64, err error) {
	return relayObserved(ctx, client, upstream, clientReader, onBytes, nil, nil)
}

func relayObserved(ctx context.Context, client, upstream net.Conn, clientReader *bufio.Reader, onBytes func(up, down int64), inspectUp, inspectDown func([]byte)) (up, down int64, err error) {
	defer client.Close()
	defer upstream.Close()
	var src io.Reader = client
	if clientReader != nil {
		src = clientReader
	}
	var upSrc io.Reader = src
	var downSrc io.Reader = upstream
	if onBytes != nil || inspectUp != nil || inspectDown != nil {
		upSrc = &relayProgressReader{r: src, upload: true, onBytes: onBytes, inspect: inspectUp}
		downSrc = &relayProgressReader{r: upstream, upload: false, onBytes: onBytes, inspect: inspectDown}
	}
	type result struct {
		upload bool
		n      int64
		err    error
	}
	results := make(chan result, 2)
	pump := func(dst net.Conn, src io.Reader, upload bool) {
		n, err := io.Copy(dst, src)
		if err == nil {
			err = closeWrite(dst)
			// On macOS a peer may already have disconnected when we
			// forward FIN after EOF. Preserve all copy errors, including
			// resets, and only ignore this redundant shutdown.
			if errors.Is(err, syscall.ENOTCONN) {
				err = nil
			}
		}
		results <- result{upload, n, err}
	}
	go pump(upstream, upSrc, true)
	go pump(client, downSrc, false)
	done := ctx.Done()
	var drain <-chan time.Time
	for remaining := 2; remaining > 0; {
		select {
		case r := <-results:
			remaining--
			if r.upload {
				up = r.n
			} else {
				down = r.n
			}
			if err == nil && r.err != nil {
				err = ErrTransfer
			}
			if remaining == 1 && err == nil {
				drain = time.After(30 * time.Second)
			}
		case <-done:
			err = ctx.Err()
		case <-drain:
			err = context.DeadlineExceeded
		}
		if err != nil && remaining != 0 {
			client.Close()
			upstream.Close()
			done, drain = nil, nil
		}
	}
	return up, down, err
}
