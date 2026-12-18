package app

import (
	"context"
	"io"
	"net"
	"time"
)

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

type contextWriter struct {
	ctx context.Context
	w   io.Writer
}

func (w contextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.w.Write(p)
}

// idleConn limits stalled transfers while allowing continuous progress up to end.
type idleConn struct {
	net.Conn
	idle time.Duration
	end  time.Time
}

func (c *idleConn) deadline() time.Time {
	d := time.Now().Add(c.idle)
	if !c.end.IsZero() && c.end.Before(d) {
		return c.end
	}
	return d
}
func (c *idleConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(c.deadline()); err != nil {
		return 0, err
	}
	n, err := c.Conn.Read(p)
	if n > 0 {
		_ = c.SetReadDeadline(c.deadline())
	}
	return n, err
}
func (c *idleConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(c.deadline()); err != nil {
		return 0, err
	}
	n, err := c.Conn.Write(p)
	if n > 0 {
		_ = c.SetWriteDeadline(c.deadline())
	}
	return n, err
}
