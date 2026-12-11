package hub

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
)

// SHIP 9.2: outgoing TLS records must stay within 1024 bytes; crypto/tls writes at most one record
// per small Write. 960 bytes leave room for the CBC-SHA256 IV, MAC and padding.
const maxTLSWrite = 960

// recordLimitConn splits every write into chunks of at most maxTLSWrite bytes.
type recordLimitConn struct {
	*tls.Conn
}

func (c *recordLimitConn) Write(b []byte) (int, error) {
	var n int
	for len(b) > 0 {
		m, err := c.Conn.Write(b[:min(len(b), maxTLSWrite)])
		n += m
		if err != nil {
			return n, err
		}
		b = b[m:]
	}
	return n, nil
}

// recordLimitListener wraps the connections of a TLS listener in recordLimitConn.
type recordLimitListener struct {
	net.Listener
}

func (l recordLimitListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &recordLimitConn{conn.(*tls.Conn)}, nil
}

type tlsConnKey struct{}

// tlsConnContext keeps the connection in the request context: before Go 1.27, net/http
// fills in Request.TLS only for a bare *tls.Conn, or before the handshake.
func tlsConnContext(ctx context.Context, conn net.Conn) context.Context {
	return context.WithValue(ctx, tlsConnKey{}, conn)
}

// requestTLS returns the TLS state of the connection the request arrived on.
func requestTLS(r *http.Request) *tls.ConnectionState {
	if conn, ok := r.Context().Value(tlsConnKey{}).(*recordLimitConn); ok {
		state := conn.ConnectionState()
		return &state
	}
	return r.TLS
}
