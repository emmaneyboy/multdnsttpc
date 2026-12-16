package dnsttclient

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"www.bamsoftware.com/git/dnstt.git/turbotunnel"
)

const dialTimeout = 30 * time.Second

// TLSPacketConn is a TLS- and TCP-based transport for DNS messages, used for
// DNS over TLS (DoT). Its WriteTo and ReadFrom methods exchange DNS messages
// over a TLS channel, prefixing each message with a two-octet length field as
// in DNS over TCP.
//
// TLSPacketConn deals only with already formatted DNS messages. It does not
// handle encoding information into the messages. That is rather the
// responsibility of DNSPacketConn.
//
// https://tools.ietf.org/html/rfc7858
type TLSPacketConn struct {
	// QueuePacketConn is the direct receiver of ReadFrom and WriteTo calls.
	// recvLoop and sendLoop take the messages out of the receive and send
	// queues and actually put them on the network.
	*turbotunnel.QueuePacketConn

	ctx    context.Context
	cancel context.CancelFunc
	logf   LogFunc

	connMu sync.Mutex
	conn   net.Conn

	closeOnce sync.Once
}

// NewTLSPacketConn creates a new TLSPacketConn configured to use the TLS
// server at addr as a DNS over TLS resolver. It maintains a TLS connection to
// the resolver, reconnecting as necessary. It closes the connection if any
// reconnection attempt fails.
func NewTLSPacketConn(ctx context.Context, addr string, dialTLSContext func(ctx context.Context, network, addr string) (net.Conn, error), logf LogFunc) (*TLSPacketConn, error) {
	cctx, cancel := context.WithCancel(ctx)
	c := &TLSPacketConn{
		QueuePacketConn: turbotunnel.NewQueuePacketConn(turbotunnel.DummyAddr{}, 0),
		ctx:             cctx,
		cancel:          cancel,
		logf:            logf,
	}
	dial := func() (net.Conn, error) {
		dctx, dcancel := context.WithTimeout(c.ctx, dialTimeout)
		defer dcancel()
		return dialTLSContext(dctx, "tcp", addr)
	}
	// We maintain one TLS connection at a time, redialing it whenever it
	// becomes disconnected. We do the first dial here, outside the
	// goroutine, so that any immediate and permanent connection errors are
	// reported directly to the caller of NewTLSPacketConn.
	conn, err := dial()
	if err != nil {
		cancel()
		_ = c.QueuePacketConn.Close()
		return nil, err
	}
	if !c.setConn(conn) {
		_ = conn.Close()
		cancel()
		_ = c.QueuePacketConn.Close()
		return nil, context.Canceled
	}
	go c.run(conn, dial)
	go func() {
		<-cctx.Done()
		_ = c.Close()
	}()
	return c, nil
}

func (c *TLSPacketConn) run(conn net.Conn, dial func() (net.Conn, error)) {
	defer c.Close()
	for {
		var wg sync.WaitGroup
		var closeConn sync.Once
		shutdown := func() { closeConn.Do(func() { _ = conn.Close() }) }
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := c.recvLoop(conn); err != nil && c.ctx.Err() == nil {
				emit(c.logf, "warn", "dot recv: %v", err)
			}
			shutdown()
		}()
		go func() {
			defer wg.Done()
			if err := c.sendLoop(conn); err != nil && c.ctx.Err() == nil {
				emit(c.logf, "warn", "dot send: %v", err)
			}
			shutdown()
		}()
		wg.Wait()
		c.clearConn(conn)
		_ = conn.Close()
		if c.ctx.Err() != nil {
			return
		}

		// Whenever the TLS connection dies, redial a new one.
		next, err := dial()
		if err != nil {
			if c.ctx.Err() == nil {
				emit(c.logf, "warn", "dot reconnect: %v", err)
			}
			return
		}
		if c.ctx.Err() != nil {
			_ = next.Close()
			return
		}
		if !c.setConn(next) {
			_ = next.Close()
			return
		}
		conn = next
	}
}

func (c *TLSPacketConn) setConn(conn net.Conn) bool {
	c.connMu.Lock()
	defer c.connMu.Unlock()
	if c.ctx.Err() != nil {
		return false
	}
	c.conn = conn
	return true
}

func (c *TLSPacketConn) clearConn(conn net.Conn) {
	c.connMu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	c.connMu.Unlock()
}

func (c *TLSPacketConn) closeActiveConn() {
	c.connMu.Lock()
	conn := c.conn
	c.conn = nil
	c.connMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// Close tears down the packet queue and the active TLS connection, which also
// makes the reconnect loop exit. It is safe to call more than once.
func (c *TLSPacketConn) Close() error {
	c.closeOnce.Do(func() {
		c.cancel()
		c.closeActiveConn()
		_ = c.QueuePacketConn.Close()
	})
	return nil
}

// recvLoop reads length-prefixed messages from conn and passes them to the
// incoming queue.
func (c *TLSPacketConn) recvLoop(conn net.Conn) error {
	br := bufio.NewReader(conn)
	for {
		var length uint16
		err := binary.Read(br, binary.BigEndian, &length)
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			return err
		}
		p := make([]byte, int(length))
		_, err = io.ReadFull(br, p)
		if err != nil {
			return err
		}
		c.QueuePacketConn.QueueIncoming(p, turbotunnel.DummyAddr{})
	}
}

// sendLoop reads messages from the outgoing queue and writes them,
// length-prefixed, to conn.
func (c *TLSPacketConn) sendLoop(conn net.Conn) error {
	bw := bufio.NewWriter(conn)
	outgoing := c.QueuePacketConn.OutgoingQueue(turbotunnel.DummyAddr{})
	for {
		var p []byte
		select {
		case <-c.QueuePacketConn.Closed():
			return nil
		case p = <-outgoing:
		}
		if len(p) > 0xffff {
			return fmt.Errorf("dot packet is %d bytes, maximum is %d", len(p), 0xffff)
		}
		length := uint16(len(p))
		err := binary.Write(bw, binary.BigEndian, &length)
		if err != nil {
			return err
		}
		_, err = bw.Write(p)
		if err != nil {
			return err
		}
		err = bw.Flush()
		if err != nil {
			return err
		}
	}
}
