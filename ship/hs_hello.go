package ship

import (
	"time"

	"github.com/enbility/ship-go/logging"
	"github.com/enbility/ship-go/model"
	"github.com/enbility/ship-go/util"
)

// Handshake Hello covers the states smeHello...

// SME_HELLO_STATE_READY_INIT
func (c *ShipConnection) handshakeHello_Init() {
	if err := c.handshakeHelloSend(model.ConnectionHelloPhaseTypeReady, getHelloInitTimeout(), false); err != nil {
		c.setAndHandleState(model.SmeHelloStateAbort)
		return
	}

	c.setState(model.SmeHelloStateReadyListen, nil)
}

// SME_HELLO_STATE_READY_LISTEN
func (c *ShipConnection) handshakeHello_ReadyListen(timeout bool, message []byte) {
	if timeout {
		c.handshakeHello_ReadyTimeout()
		return
	}

	var helloReturnMsg model.ConnectionHello
	if err := c.processShipJsonMessage(message, &helloReturnMsg); err != nil {
		c.setAndHandleState(model.SmeHelloStateAbort)
		return
	}

	hello := helloReturnMsg.ConnectionHello

	switch hello.Phase {
	case model.ConnectionHelloPhaseTypeReady:
		// HELLO_OK
		c.setState(model.SmeHelloStateOk, nil)

	case model.ConnectionHelloPhaseTypePending:
		// the phase is still pending an no prolongationRequest is set, ignore the message
		if hello.ProlongationRequest == nil {
			return
		}

		// if we got a prolongation request, accept it
		if *hello.ProlongationRequest {
			// SHIP 13.4.4.1.3, common procedure to decide an incoming prolongation request: an
			// accepted request increases the Wait-For-Ready-Timer by T_hello_inc. Restarting it
			// would lose the time that was left.
			if c.acceptProlongationRequest() &&
				c.extendHandshakeTimer(timeoutTimerTypeWaitForReady, getHelloIncTimeout()) {
				c.acceptedProlongationRequests++
			}

			// common procedure for sending an SME "hello" update: announce the current value of
			// the Wait-For-Ready-Timer, and none if it is not active
			remaining, _ := c.handshakeTimerRemaining(timeoutTimerTypeWaitForReady)
			if err := c.handshakeHelloSend(model.ConnectionHelloPhaseTypeReady, remaining, false); err != nil {
				c.endHandshakeWithError(err)
			}

			return
		}

		// we do get false, which is invalid, so ignore it
		return

	case model.ConnectionHelloPhaseTypeAborted:
		c.setAndHandleState(model.SmeHelloStateRemoteAbortDone)

		return

	default:
		// don't accept any other responses
		logging.Log().Errorf("Unexpected connection hello phase: %s", hello.Phase)
		c.setAndHandleState(model.SmeHelloStateAbort)
		return
	}

	c.handleState(false, nil)
}

// acceptProlongationRequest decides an incoming prolongation request in state READY.
//
// SHIP 13.4.4.1.3 requires accepting at least two prolongation requests and sets no maximum, but
// leaves every further one to the SME User ("Otherwise: No specific action required"). The first
// two are therefore accepted unconditionally, even when the application does not allow waiting
// for trust: in state READY that request comes from a peer that needs more time, not from this
// node waiting for its own trust decision.
//
// Each accepted request adds T_hello_inc, so accepting every further one would let a burst push
// the deadline arbitrarily far out. A further request is only accepted while at most T_hello_init
// is left, and while the application still allows waiting: a peer asking in time before the
// deadline is served, and the timer never exceeds T_hello_init + 2 * T_hello_inc.
func (c *ShipConnection) acceptProlongationRequest() bool {
	// SHIP 13.4.4.1.3: the first two prolongation requests SHALL be accepted
	if c.acceptedProlongationRequests < helloProlongationRequestsAlwaysAccepted {
		return true
	}

	// any further one is the SME User's choice: only while at most T_hello_init is left, and while
	// the application still allows waiting
	remaining, running := c.handshakeTimerRemaining(timeoutTimerTypeWaitForReady)
	if !running || remaining > getHelloInitTimeout() {
		return false
	}

	return c.infoProvider.AllowWaitingForTrust(c.remoteSKI)
}

func (c *ShipConnection) handshakeHello_ReadyTimeout() {
	c.setAndHandleState(model.SmeHelloStateAbort)
}

// SME_HELLO_ABORT
func (c *ShipConnection) handshakeHello_Abort() {
	c.stopTimerSafe()

	if err := c.handshakeHelloSend(model.ConnectionHelloPhaseTypeAborted, 0, false); err != nil {
		c.endHandshakeWithError(err)
		return
	}

	c.setAndHandleState(model.SmeHelloStateAbortDone)
}

// SME_HELLO_PENDING_INIT
func (c *ShipConnection) handshakeHello_PendingInit() {
	if err := c.handshakeHelloSend(model.ConnectionHelloPhaseTypePending, getHelloInitTimeout(), false); err != nil {
		c.endHandshakeWithError(err)
		return
	}

	c.setState(model.SmeHelloStatePendingListen, nil)

	if !c.infoProvider.AllowWaitingForTrust(c.remoteSKI) {
		c.setAndHandleState(model.SmeHelloStateAbort)
	}
}

// SME_HELLO_PENDING_LISTEN
func (c *ShipConnection) handshakeHello_PendingListen(timeout bool, message []byte) {
	if timeout {
		// The device needs to be in a state for the user to allow trusting the device
		// e.g. either the web UI or by other means
		if !c.infoProvider.AllowWaitingForTrust(c.remoteSKI) {
			c.handshakeHello_PendingTimeout()
		} else {
			c.handshakeHello_PendingProlongationRequest()
		}

		return
	}

	var helloReturnMsg model.ConnectionHello
	if err := c.processShipJsonMessage(message, &helloReturnMsg); err != nil {
		c.setAndHandleState(model.SmeHelloStateAbort)
		return
	}

	hello := helloReturnMsg.ConnectionHello

	switch hello.Phase {
	case model.ConnectionHelloPhaseTypeReady:
		if hello.Waiting == nil {
			c.setAndHandleState(model.SmeHelloStateAbort)
			return
		}

		c.stopTimerSafe()

		newDuration := receivedWaiting(*hello.Waiting)
		duration := tHelloProlongThrInc
		if newDuration >= duration {
			// the duration has to be reduced
			duration = newDuration - duration

			// check if it is less than T_hello_prolong_min
			if newDuration >= tHelloProlongMin {
				c.setHandshakeTimer(timeoutTimerTypeSendProlongationRequest, duration)
				return
			}
		}

		if newDuration < tHelloProlongMin {
			// SHIP protocol violation: waiting time below minimum threshold (1 second)
			// Abort connection to prevent potential timing attacks and ensure protocol compliance
			// This protects against malicious devices sending extremely short waiting times
			// that could bypass prolongation mechanisms or cause race conditions
			c.setAndHandleState(model.SmeHelloStateAbort)
		}

	case model.ConnectionHelloPhaseTypePending:
		if hello.Waiting != nil && hello.ProlongationRequest == nil {
			c.stopTimerSafe()

			newDuration := receivedWaiting(*hello.Waiting)
			c.lastReceivedWaitingValue = newDuration
			duration := tHelloProlongThrInc
			if newDuration >= duration {
				// the duration has to be reduced
				duration = newDuration - duration

				// check if it is less than T_hello_prolong_min
				if newDuration >= tHelloProlongMin {
					c.setHandshakeTimer(timeoutTimerTypeSendProlongationRequest, duration)
					return
				}
			}

			if newDuration < tHelloProlongMin {
				// SHIP protocol violation: waiting time below minimum threshold (1 second)
				// Abort connection to prevent potential timing attacks and ensure protocol compliance
				// This protects against malicious devices sending extremely short waiting times
				// that could bypass prolongation mechanisms or cause race conditions
				c.setAndHandleState(model.SmeHelloStateAbort)
			}

			return
		}

		if hello.Waiting == nil && hello.ProlongationRequest != nil && *hello.ProlongationRequest {
			// if we got a prolongation request, accept it
			if err := c.handshakeHelloSend(model.ConnectionHelloPhaseTypePending, getHelloInitTimeout(), false); err != nil {
				c.endHandshakeWithError(err)
			}

			return
		}

		c.setAndHandleState(model.SmeHelloStateAbort)

	case model.ConnectionHelloPhaseTypeAborted:
		c.setAndHandleState(model.SmeHelloStateRemoteAbortDone)
		return

	default:
		// don't accept any other responses
		logging.Log().Errorf("Unexpected connection hello phase: %s", hello.Phase)
		c.setAndHandleState(model.SmeHelloStateAbort)
		return
	}

	c.handleState(false, nil)
}

// receivedWaiting converts a peer's "waiting" value. SHIP sets no maximum, so it is capped at the
// longest this node grants itself, which also keeps the conversion from overflowing.
func receivedWaiting(waiting uint) time.Duration {
	limit := getHelloInitTimeout() + helloProlongationRequestsAlwaysAccepted*getHelloIncTimeout()
	return time.Duration(min(waiting, uint(limit.Milliseconds()))) * time.Millisecond // #nosec G115 -- capped at limit
}

func (c *ShipConnection) handshakeHello_PendingProlongationRequest() {
	if err := c.handshakeHelloSend(model.ConnectionHelloPhaseTypePending, 0, true); err != nil {
		c.endHandshakeWithError(err)
		return
	}

	// Use the last received waiting value for the prolongation request reply timer
	timeout := c.lastReceivedWaitingValue
	if timeout == 0 {
		// Fallback to default timeout if no waiting value was received
		timeout = getHelloInitTimeout()
	}
	c.setHandshakeTimer(timeoutTimerTypeProlongRequestReply, timeout)
}

func (c *ShipConnection) handshakeHello_PendingTimeout() {
	if c.getHandshakeTimerType() != timeoutTimerTypeSendProlongationRequest {
		c.setAndHandleState(model.SmeHelloStateAbort)
		return
	}

	if err := c.handshakeHelloSend(model.ConnectionHelloPhaseTypePending, 0, true); err != nil {
		c.endHandshakeWithError(err)
		return
	}

	if c.lastReceivedWaitingValue == 0 {
		newValue := float64(getHelloInitTimeout().Milliseconds()) * 1.1
		c.lastReceivedWaitingValue = time.Duration(newValue)
	}
	c.setHandshakeTimer(timeoutTimerTypeProlongRequestReply, c.lastReceivedWaitingValue)
}

func (c *ShipConnection) handshakeHelloSend(phase model.ConnectionHelloPhaseType, waitingDuration time.Duration, prolongation bool) error {
	helloMsg := model.ConnectionHello{
		ConnectionHello: model.ConnectionHelloType{
			Phase: phase,
		},
	}

	if waitingDuration > 0 {
		helloMsg.ConnectionHello.Waiting = util.Ptr(uint(waitingDuration.Milliseconds())) //#nosec G115
	}
	if prolongation {
		helloMsg.ConnectionHello.ProlongationRequest = &prolongation
	}

	if err := c.sendShipModel(model.MsgTypeControl, helloMsg); err != nil {
		return err
	}
	return nil
}
