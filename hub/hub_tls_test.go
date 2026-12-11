package hub

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/enbility/ship-go/api"
	"github.com/enbility/ship-go/cert"
	"github.com/enbility/ship-go/model"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordSniffer passes bytes through unchanged and records the largest TLS application-data record.
type recordSniffer struct {
	buf []byte
	max atomic.Int64
}

func (s *recordSniffer) Write(b []byte) (int, error) {
	s.buf = append(s.buf, b...)
	for len(s.buf) >= 5 {
		length := int(s.buf[3])<<8 | int(s.buf[4])
		if len(s.buf) < 5+length {
			break
		}
		if s.buf[0] == 23 && int64(length) > s.max.Load() { // 23: application_data
			s.max.Store(int64(length))
		}
		s.buf = s.buf[5+length:]
	}
	return len(b), nil
}

// startRecordRelay forwards TCP connections to target and sniffs the TLS records in both directions.
func startRecordRelay(t *testing.T, target string) (string, *recordSniffer, *recordSniffer) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	toServer, toClient := &recordSniffer{}, &recordSniffer{}
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				return
			}
			go func() { _, _ = io.Copy(io.MultiWriter(toServer, server), client); _ = server.Close() }()
			go func() { _, _ = io.Copy(io.MultiWriter(toClient, client), server); _ = client.Close() }()
		}
	}()

	return ln.Addr().String(), toServer, toClient
}

// SHIP 9.2: no outgoing TLS record may exceed 1024 bytes, on the client and on the server side.
func TestTLSRecordsWithin1024Bytes(t *testing.T) {
	for _, suite := range cert.CipherSuites {
		t.Run(tls.CipherSuiteName(suite), func(t *testing.T) { testTLSRecordSize(t, suite) })
	}

	// The hub's own server must still hand the TLS state of the wrapped connection to ServeHTTP.
	t.Run("hub_server", func(t *testing.T) {
		serverCert, serverSKI, _ := legitimateCertificate(t, "hub-server")
		server := newDUT(t, serverCert)

		client := newSecTestHub(t)
		service := newRemoteService(t, serverSKI, "", "")
		var conn *websocket.Conn
		var err error
		require.Eventually(t, func() bool {
			conn, err = client.establishWebSocketConnection("127.0.0.1", strconv.Itoa(server.port), "/ship/", nil, service)
			return err == nil
		}, 2*time.Second, 10*time.Millisecond)
		defer conn.Close()

		require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, model.ShipInit))
		_, msg, err := conn.ReadMessage()
		require.NoError(t, err, "the server rejected the connection")
		assert.Equal(t, model.ShipInit, msg)
	})
}

func testTLSRecordSize(t *testing.T, suite uint16) {
	serverCert, serverSKI, _ := legitimateCertificate(t, "server")

	var serverTLS atomic.Bool
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serverTLS.Store(requestTLS(r) != nil)
			upgrader := websocket.Upgrader{Subprotocols: []string{api.ShipWebsocketSubProtocol}}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			if typ, msg, err := conn.ReadMessage(); err == nil {
				_ = conn.WriteMessage(typ, msg)
			}
		}),
		ConnContext: tlsConnContext,
	}
	config := &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAnyClientCert,
		CipherSuites: []uint16{suite},
		MaxVersion:   tls.VersionTLS12,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = server.Serve(recordLimitListener{tls.NewListener(ln, config)}) }()
	t.Cleanup(func() { _ = server.Close() })

	relay, toServer, toClient := startRecordRelay(t, ln.Addr().String())
	host, port, err := net.SplitHostPort(relay)
	require.NoError(t, err)

	hub := newSecTestHub(t)
	conn, err := hub.establishWebSocketConnection(host, port, "/ship/", nil, newRemoteService(t, serverSKI, "", ""))
	require.NoError(t, err)
	defer conn.Close()

	msg := make([]byte, 8192)
	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, msg))
	_, echo, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, msg, echo)
	assert.True(t, serverTLS.Load(), "the handler must still see the TLS state")

	assert.Positive(t, toServer.max.Load())
	assert.LessOrEqual(t, toServer.max.Load(), int64(1024), "client record too large")
	assert.Positive(t, toClient.max.Load())
	assert.LessOrEqual(t, toClient.max.Load(), int64(1024), "server record too large")
}
