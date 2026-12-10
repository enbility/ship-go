//go:build !test

// SPDX-License-Identifier: MIT

package ship_test

import (
	"github.com/enbility/ship-go/model"
	"github.com/enbility/ship-go/ship"
	"testing"
	"time"
)

// This checks production deadlines. The upstream "test" build intentionally
// shortens Hello to 500ms, so the real 10s CMI/60s Hello comparison is separate.
func TestEarlyReplyKeepsNextPhaseTimer(t *testing.T) {
	w := &earlyReplyTransport{earlyReply: true}
	c := ship.NewConnectionHandler(earlyReplyInformation{}, w, ship.ShipRoleClient, "local-test", "remote-test", "remote-id")
	defer c.CloseConnection(false, 1000, "test finished")
	c.Run()
	time.Sleep(10200 * time.Millisecond)
	state, err := c.ShipHandshakeState()
	if state != model.SmeHelloStateReadyListen || err != nil {
		t.Fatalf("CMI timer replaced the next phase timer: state=%d error=%v", state, err)
	}
}
