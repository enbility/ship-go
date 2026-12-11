package ship

import (
	"fmt"
	"time"

	"github.com/enbility/ship-go/api"
	"github.com/enbility/ship-go/logging"
	"github.com/enbility/ship-go/model"
)

// handle incoming SHIP messages and coordinate Handshake States
func (c *ShipConnection) handleShipMessage(timeout bool, message []byte) {
	if len(message) > 2 {
		var closeMsg model.ConnectionClose
		err := c.processShipJsonMessage(message, &closeMsg)
		if err == nil && closeMsg.ConnectionClose.Phase != "" {
			switch closeMsg.ConnectionClose.Phase {
			case model.ConnectionClosePhaseTypeAnnounce:
				// SHIP 13.4.7: Connection Termination Confirm
				closeMessage := model.ConnectionClose{
					ConnectionClose: model.ConnectionCloseType{
						Phase: model.ConnectionClosePhaseTypeConfirm,
					},
				}

				_ = c.sendShipModel(model.MsgTypeEnd, closeMessage)

				// wait a bit to let it send
				<-time.After(500 * time.Millisecond)

				//
				c.dataWriter.CloseDataConnection(4001, "close")
				c.infoProvider.HandleConnectionClosed(c, c.getState() == model.SmeStateComplete)
			case model.ConnectionClosePhaseTypeConfirm:
				// we got a confirmation so close this connection
				c.dataWriter.CloseDataConnection(4001, "close")
				c.infoProvider.HandleConnectionClosed(c, c.getState() == model.SmeStateComplete)
			}

			return
		}
	}

	c.handleState(timeout, message)
}

// set a new handshake state and handle timers if needed
func (c *ShipConnection) setState(newState model.ShipMessageExchangeState, err error) {
	// Phase 1: Update state atomically while holding lock
	var timerOp func()
	var shouldNotify bool
	var notifyState model.ShipState

	c.mux.Lock()
	oldState := c.smeState
	c.smeState = newState
	logging.Log().Trace(c.RemoteSKI(), "SHIP state changed to:", newState)

	// Determine timer operation while holding lock, but don't execute it yet
	switch newState {
	case model.SmeHelloStateReadyInit:
		timerOp = func() { c.setHandshakeTimer(timeoutTimerTypeWaitForReady, getHelloInitTimeout()) }
	case model.SmeHelloStatePendingInit:
		timerOp = func() { c.setHandshakeTimer(timeoutTimerTypeWaitForReady, getHelloInitTimeout()) }
	case model.SmeHelloStateOk:
		timerOp = func() { c.stopTimerSafe() }
	case model.SmeHelloStateAbort, model.SmeHelloStateAbortDone, model.SmeHelloStateRemoteAbortDone, model.SmeHelloStateRejected:
		timerOp = func() { c.stopTimerSafe() }
	case model.SmeProtHStateClientListenChoice:
		timerOp = func() { c.setHandshakeTimer(timeoutTimerTypeWaitForReady, getCmiTimeout()) }
	case model.SmeProtHStateClientOk:
		timerOp = func() { c.stopTimerSafe() }
	}

	c.smeError = nil
	if oldState != newState {
		c.smeError = err
		shouldNotify = true
		notifyState = model.ShipState{
			State: newState,
			Error: err,
		}
	}
	c.mux.Unlock()

	// Phase 2: Execute timer operations and notifications without holding lock
	if timerOp != nil {
		timerOp()
	}

	if shouldNotify {
		c.infoProvider.HandleShipHandshakeStateUpdate(c.remoteSKI, notifyState)
	}
}

func (c *ShipConnection) getState() model.ShipMessageExchangeState {
	c.mux.Lock()
	defer c.mux.Unlock()

	return c.smeState
}

// handle handshake state transitions
func (c *ShipConnection) handleState(timeout bool, message []byte) {
	switch c.getState() {
	case model.SmeStateError:
		logging.Log().Debug(c.RemoteSKI(), "connection is in error state")
		return

	// cmiStateInit
	case model.CmiStateInitStart:
		// triggered without a message received
		c.handshakeInit_cmiStateInitStart()

	case model.CmiStateClientWait:
		if timeout {
			c.endHandshakeWithError(fmt.Errorf("%w: SHIP client handshake with remote SKI %s (state: %v)",
				api.ErrConnectionTimeout, c.remoteSKI, model.CmiStateClientWait))
			return
		}

		c.handshakeInit_cmiStateClientWait(message)

	case model.CmiStateServerWait:
		if timeout {
			c.endHandshakeWithError(fmt.Errorf("%w: SHIP server handshake with remote SKI %s (state: %v)",
				api.ErrConnectionTimeout, c.remoteSKI, model.CmiStateServerWait))
			return
		}
		c.handshakeInit_cmiStateServerWait(message)

	// smeHello

	case model.SmeHelloState:
		// check if the service is already trusted, auto accept is true or the role is client,
		// which means it was initiated from this service usually by triggering the
		// pairing service
		// go to substate ready if so, otherwise to substate pending

		if c.infoProvider.IsRemoteServiceForSKIPaired(c.remoteSKI) ||
			c.infoProvider.IsAutoAcceptEnabled() ||
			c.role == ShipRoleClient {
			c.setState(model.SmeHelloStateReadyInit, nil)
		} else {
			c.setState(model.SmeHelloStatePendingInit, nil)
		}
		c.handleState(timeout, message)

	case model.SmeHelloStateReadyInit:
		// SHIP 13.4.4.1.3: messages received here are subject of READY_LISTEN
		if message != nil {
			c.handshakeHello_ReadyListen(timeout, message)
			return
		}
		c.handshakeHello_Init()

	case model.SmeHelloStateReadyListen:
		c.handshakeHello_ReadyListen(timeout, message)

	case model.SmeHelloStatePendingInit:
		c.handshakeHello_PendingInit()

	case model.SmeHelloStatePendingListen:
		c.handshakeHello_PendingListen(timeout, message)

	case model.SmeHelloStateOk:
		c.handshakeProtocol_Init()

	case model.SmeHelloStateAbort:
		c.handshakeHello_Abort()

	case model.SmeHelloStateAbortDone, model.SmeHelloStateRemoteAbortDone:
		go func() {
			<-time.After(tAbortDelay)
			c.CloseConnection(false, 4452, "Node rejected by application")
		}()

	// smeProtocol

	case model.SmeProtHStateServerListenProposal:
		if timeout {
			// TC_SHIP_PROT_003: no protocol handshake arrived within the wait
			// timer -> common abort with error=1 (timeout)
			c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeTimeout)
			return
		}
		c.handshakeProtocol_smeProtHStateServerListenProposal(message)

	case model.SmeProtHStateServerListenConfirm:
		if timeout {
			c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeTimeout)
			return
		}
		c.handshakeProtocol_smeProtHStateServerListenConfirm(message)

	case model.SmeProtHStateClientListenChoice:
		if timeout {
			// TC_SHIP_PROT_004: no select arrived within the wait timer ->
			// common abort with error=1 (timeout)
			c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeTimeout)
			return
		}
		c.stopTimerSafe()
		c.handshakeProtocol_smeProtHStateClientListenChoice(message)

	case model.SmeProtHStateClientOk:
		c.setAndHandleState(model.SmePinStateCheckInit)

	case model.SmeProtHStateServerOk:
		c.setAndHandleState(model.SmePinStateCheckInit)

	// smePinState

	case model.SmePinStateCheckInit:
		c.handshakePin_Init()

	case model.SmePinStateCheckListen:
		c.handshakePin_smePinStateCheckListen(message)

	case model.SmePinStateCheckOk:
		// SHIP 13.4.4.3: PIN verification succeeded, so both sides enable connection data exchange
		c.enterConnectionDataExchange()
		// SHIP 13.4.6.2: access methods identification runs in parallel to connection data exchange
		c.handshakeAccessMethods_Init()

	// connection data exchange (SHIP 13.4.5), with access methods identification (SHIP 13.4.6)
	// running in parallel

	case model.SmeAccessMethodsRequest:
		if timeout {
			// SHIP 13.4.6.2.1: the requester CAN close the connection if it does not receive a
			// proper "access methods" message in time
			c.endDataExchangeWithError(fmt.Errorf("%w: no access methods response from remote SKI %s within %v",
				api.ErrConnectionTimeout, c.remoteSKI, getAccessMethodsTimeout()))
			return
		}
		c.handleDataExchangeSmeMessage(message)

	case model.SmeStateComplete:
		// no timer runs once complete, so a timeout here is a stale one
		if timeout {
			return
		}
		c.handleDataExchangeSmeMessage(message)
	}
}

// set a state and trigger handling it
func (c *ShipConnection) setAndHandleState(state model.ShipMessageExchangeState) {
	c.setState(state, nil)
	c.handleState(false, nil)
}

// access methods identification succeeded and the remote's SHIP ID is verified, so the connection
// is complete. SPINE processing was already set up when connection data exchange was entered.
func (c *ShipConnection) approveHandshake() {
	c.stopTimerSafe()
	c.setState(model.SmeStateComplete, nil)
}

// end the handshake process because of an error
func (c *ShipConnection) endHandshakeWithError(err error) {
	c.stopTimerSafe()

	c.setState(model.SmeStateError, err)

	logging.Log().Debug(c.RemoteSKI(), "SHIP handshake error:", err)

	c.CloseConnection(true, 0, err.Error())

	state := model.ShipState{
		State: model.SmeStateError,
		Error: err,
	}
	c.infoProvider.HandleShipHandshakeStateUpdate(c.remoteSKI, state)
}

// end a connection that already entered connection data exchange because of an error
//
// Unlike endHandshakeWithError this announces the termination first, per SHIP 13.4.7, so that a
// data message still in flight can be completed. CloseConnection only announces while the state
// is a data exchange state, which is why the error state is set afterwards.
func (c *ShipConnection) endDataExchangeWithError(err error) {
	c.stopTimerSafe()

	logging.Log().Debug(c.RemoteSKI(), "SHIP data exchange error:", err)

	c.CloseConnection(true, 0, err.Error())

	c.setState(model.SmeStateError, err)
}

// enterConnectionDataExchange hands the connection to the application, so SPINE data is processed
// from now on without waiting for the access methods exchange (SHIP IG Transport and Connectivity
// 2.1 "Immediate readiness"). This is the only place the application is handed the connection.
//
// Incoming SPINE data is also only delivered in a data exchange state. The first one,
// SmeAccessMethodsRequest, is set by handshakeAccessMethods_Init right after this.
func (c *ShipConnection) enterConnectionDataExchange() {
	c.setDataReader(c.infoProvider.SetupRemoteService(c.remoteSKI, c))
}

// isDataExchangeState reports whether a state belongs to SHIP connection data exchange (SHIP
// 13.4.5). Both sides enable it once PIN verification succeeded (SHIP 13.4.4.3), and access
// methods identification then runs in parallel to it (SHIP 13.4.6.2), so SmeAccessMethodsRequest
// and SmeStateApproved are data exchange states just like SmeStateComplete.
func isDataExchangeState(state model.ShipMessageExchangeState) bool {
	switch state {
	case model.SmeAccessMethodsRequest, model.SmeStateApproved, model.SmeStateComplete:
		return true
	default:
		return false
	}
}

// set the handshake timer to a new duration and start the channel
func (c *ShipConnection) setHandshakeTimer(timerType timeoutTimerType, duration time.Duration) {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	// Stop the previous timer under the same lock, so two concurrent calls can't both stop
	// the same timer and then each start one, leaving the first one running unstopped.
	c.stopHandshakeTimerLocked()

	// Create a new done channel for this timer
	c.handshakeTimerDone = make(chan struct{})
	done := c.handshakeTimerDone

	c.handshakeTimerType = timerType
	c.handshakeTimerRunning = true
	c.handshakeTimerDeadline = time.Now().Add(duration)
	c.handshakeTimer = time.AfterFunc(duration, func() {
		defer close(done) // Signal completion when this goroutine exits

		c.handshakeTimerMux.Lock()
		// Check if this timer is still the active one. Checking for nil is not enough: a timer
		// that fired just before being replaced would otherwise take over and expire its successor.
		if c.handshakeTimer == nil || c.handshakeTimerDone != done {
			c.handshakeTimerMux.Unlock()
			return
		}
		c.handshakeTimer = nil
		c.handshakeTimerRunning = false
		c.handshakeTimerMux.Unlock()

		c.handleState(true, nil)
	})
}

// stopHandshakeTimer stops the timer and returns a channel that closes when the timer goroutine completes
func (c *ShipConnection) stopHandshakeTimer() <-chan struct{} {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	return c.stopHandshakeTimerLocked()
}

// stopHandshakeTimerLocked is stopHandshakeTimer for callers already holding handshakeTimerMux
func (c *ShipConnection) stopHandshakeTimerLocked() <-chan struct{} {
	c.stopProlongTimerLocked()

	if c.handshakeTimer == nil {
		// No timer running, return closed channel
		ch := make(chan struct{})
		close(ch)
		return ch
	}

	// Stop the timer
	stopped := c.handshakeTimer.Stop()
	done := c.handshakeTimerDone
	c.handshakeTimer = nil
	c.handshakeTimerRunning = false

	// If we successfully stopped the timer (it hadn't fired yet),
	// we need to close the done channel ourselves since the timer
	// function won't run to close it
	if stopped && done != nil {
		// Use a goroutine to avoid potential deadlock if someone is waiting on done
		go func() {
			// Ensure we don't panic on double close (defensive programming)
			defer func() { recover() }()
			close(done)
		}()
	}

	return done
}

// setProlongTimer starts a prolongation timer of state PENDING, replacing the running one
func (c *ShipConnection) setProlongTimer(timerType timeoutTimerType, duration time.Duration) {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	c.stopProlongTimerLocked()

	var timer *time.Timer
	timer = time.AfterFunc(duration, func() {
		c.handshakeTimerMux.Lock()
		if c.prolongTimer != timer {
			c.handshakeTimerMux.Unlock()
			return
		}
		c.prolongTimer = nil
		c.handshakeTimerMux.Unlock()

		if c.getState() == model.SmeHelloStatePendingListen {
			c.handshakeHello_PendingTimeout(timerType)
		}
	})
	c.prolongTimer = timer
	c.prolongTimerType = timerType
	c.prolongTimerDeadline = time.Now().Add(duration)
}

func (c *ShipConnection) stopProlongTimer() {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	c.stopProlongTimerLocked()
}

func (c *ShipConnection) stopProlongTimerLocked() {
	if c.prolongTimer != nil {
		c.prolongTimer.Stop()
		c.prolongTimer = nil
	}
}

func (c *ShipConnection) getHandshakeTimerRunning() bool {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	return c.handshakeTimerRunning
}

func (c *ShipConnection) getHandshakeTimerType() timeoutTimerType {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	return c.handshakeTimerType
}

// handshakeTimerRemaining returns the time left on the running handshake or prolongation timer,
// if it is of the given type
func (c *ShipConnection) handshakeTimerRemaining(timerType timeoutTimerType) (time.Duration, bool) {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	if c.prolongTimer != nil && c.prolongTimerType == timerType {
		return max(time.Until(c.prolongTimerDeadline), 0), true
	}

	if c.handshakeTimer == nil || c.handshakeTimerType != timerType {
		return 0, false
	}

	return max(time.Until(c.handshakeTimerDeadline), 0), true
}

// extendHandshakeTimer adds extra to the running handshake timer, if it is of the given type.
//
// The timer is stopped and rescheduled under handshakeTimerMux, so it cannot expire between
// reading the time left and extending it. A timer that already fired is left alone: its expiry
// is being handled. After a successful Stop its callback has not run, so Reset reuses the same
// callback and done channel.
func (c *ShipConnection) extendHandshakeTimer(timerType timeoutTimerType, extra time.Duration) bool {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	if c.handshakeTimer == nil || c.handshakeTimerType != timerType || !c.handshakeTimer.Stop() {
		return false
	}

	remaining := max(time.Until(c.handshakeTimerDeadline), 0) + extra
	c.handshakeTimerDeadline = time.Now().Add(remaining)
	c.handshakeTimer.Reset(remaining)

	return true
}

// stopTimerSafe atomically stops the handshake timer if it's running
// Returns true if the timer was stopped, false if it wasn't running
//
// This method addresses a race condition in timer management where the timer
// running state was checked without holding the lock continuously through the
// operation. The atomic implementation prevents concurrent timer operations
// from conflicting with each other.
func (c *ShipConnection) stopTimerSafe() bool {
	c.handshakeTimerMux.Lock()
	defer c.handshakeTimerMux.Unlock()

	wasRunning := c.handshakeTimerRunning
	c.stopHandshakeTimerLocked()

	return wasRunning
}

// startHandshakeTimer starts the handshake timer (exposed for testing)
func (c *ShipConnection) startHandshakeTimer(duration time.Duration, timerType timeoutTimerType) {
	c.setHandshakeTimer(timerType, duration)
}
