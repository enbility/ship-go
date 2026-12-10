// SPDX-License-Identifier: MIT

package ship_test

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/enbility/ship-go/api"
	"github.com/enbility/ship-go/model"
	"github.com/enbility/ship-go/ship"
)

type earlyReplyInformation struct{}

func (earlyReplyInformation) IsRemoteServiceForSKIPaired(string) bool                  { return true }
func (earlyReplyInformation) IsAutoAcceptEnabled() bool                                { return false }
func (earlyReplyInformation) HandleConnectionClosed(api.ShipConnectionInterface, bool) {}
func (earlyReplyInformation) ReportServiceShipID(string, string)                       {}
func (earlyReplyInformation) AllowWaitingForTrust(string) bool                         { return false }
func (earlyReplyInformation) HandleShipHandshakeStateUpdate(string, model.ShipState)   {}
func (earlyReplyInformation) SetupRemoteService(string, api.ShipConnectionDataWriterInterface) api.ShipConnectionDataReaderInterface {
	return nil
}

type earlyReplyTransport struct {
	reader     api.WebsocketDataReaderInterface
	writes     atomic.Int64
	closed     atomic.Bool
	earlyReply bool
	fail       error
}

func (t *earlyReplyTransport) InitDataProcessing(r api.WebsocketDataReaderInterface) { t.reader = r }
func (t *earlyReplyTransport) WriteMessageToWebsocketConnection([]byte) error {
	count := t.writes.Add(1)
	if t.fail != nil {
		return t.fail
	}
	if count == 1 && t.earlyReply {
		t.reader.HandleIncomingWebsocketMessage(model.ShipInit)
	}
	return nil
}
func (t *earlyReplyTransport) CloseDataConnection(int, string)       { t.closed.Store(true) }
func (t *earlyReplyTransport) IsDataConnectionClosed() (bool, error) { return t.closed.Load(), nil }

func TestClientReceivesReplyBeforeTransportReturns(t *testing.T) {
	for _, early := range []bool{false, true} {
		name := "reply_after_send"
		if early {
			name = "reply_before_send_returns"
		}
		t.Run(name, func(t *testing.T) {
			w := &earlyReplyTransport{earlyReply: early}
			c := ship.NewConnectionHandler(earlyReplyInformation{}, w, ship.ShipRoleClient, "local-test", "remote-test", "remote-id")
			defer c.CloseConnection(false, 1000, "test finished")
			c.Run()
			if !early {
				w.reader.HandleIncomingWebsocketMessage(model.ShipInit)
			}
			state, err := c.ShipHandshakeState()
			if err != nil || state != model.SmeHelloStateReadyListen || w.writes.Load() != 2 {
				t.Fatalf("valid CMI reply lost: state=%d error=%v outgoing=%d", state, err, w.writes.Load())
			}
		})
	}
}

func TestInitialWriteFailureStillClosesConnection(t *testing.T) {
	problem := errors.New("test transport failure")
	w := &earlyReplyTransport{fail: problem}
	c := ship.NewConnectionHandler(earlyReplyInformation{}, w, ship.ShipRoleClient, "local-test", "remote-test", "remote-id")
	defer c.CloseConnection(false, 1000, "test finished")
	c.Run()
	state, err := c.ShipHandshakeState()
	if state != model.SmeStateError || !errors.Is(err, problem) || !w.closed.Load() {
		t.Fatalf("initial send failure was not preserved: state=%d error=%v closed=%v", state, err, w.closed.Load())
	}
}
