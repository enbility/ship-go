package ship

import (
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/enbility/ship-go/api"
	"github.com/enbility/ship-go/logging"
	"github.com/enbility/ship-go/model"
)

// Handshake Prot covers the states smeProt...

func (c *ShipConnection) handshakeProtocol_Init() {
	switch c.role {
	case ShipRoleServer:
		c.setState(model.SmeProtHStateServerInit, nil)
		c.setHandshakeTimer(timeoutTimerTypeWaitForReady, cmiTimeout)
		c.setState(model.SmeProtHStateServerListenProposal, nil)
	case ShipRoleClient:
		c.setState(model.SmeProtHStateClientInit, nil)
		c.handshakeProtocol_smeProtHStateClientInit()
	}
}

// provide a ship.MessageProtocolHandshake struct
func (c *ShipConnection) protocolHandshake() model.MessageProtocolHandshake {
	protocolHandshake := model.MessageProtocolHandshake{
		MessageProtocolHandshake: model.MessageProtocolHandshakeType{
			Version: model.Version{Major: 1, Minor: 0},
			Formats: model.MessageProtocolFormatsType{
				Format: []model.MessageProtocolFormatType{model.MessageProtocolFormatTypeUTF8},
			},
		},
	}

	return protocolHandshake
}

func (c *ShipConnection) handshakeProtocol_smeProtHStateServerListenProposal(message []byte) {
	_, data := c.parseMessage(message, true)

	messageProtocolHandshake := model.MessageProtocolHandshake{}
	if err := json.Unmarshal([]byte(data), &messageProtocolHandshake); err != nil {
		// TC_SHIP_PROT_005: an unexpected/malformed SME message -> common abort
		// with error=2 (unexpected message)
		logging.Log().Debug(err)
		c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeUnexpectedMessage)
		return
	}

	if messageProtocolHandshake.MessageProtocolHandshake.HandshakeType != model.ProtocolHandshakeTypeTypeAnnounceMax {
		// TC_SHIP_PROT_005: a valid SME message that is not the expected
		// announceMax -> common abort with error=2 (unexpected message)
		logging.Log().Debug(fmt.Errorf("%w from remote SKI %s: expected %s, got %s",
			api.ErrInvalidHandshake, c.remoteSKI, model.ProtocolHandshakeTypeTypeAnnounceMax,
			messageProtocolHandshake.MessageProtocolHandshake.HandshakeType))
		c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeUnexpectedMessage)
		return
	}

	c.stopTimerSafe()

	protocolHandshake := c.protocolHandshake()
	protocolHandshake.MessageProtocolHandshake.HandshakeType = model.ProtocolHandshakeTypeTypeSelect

	if err := c.sendShipModel(model.MsgTypeControl, protocolHandshake); err != nil {
		c.endHandshakeWithError(err)
		return
	}

	c.setHandshakeTimer(timeoutTimerTypeWaitForReady, cmiTimeout)

	c.setState(model.SmeProtHStateServerListenConfirm, nil)
}

func (c *ShipConnection) handshakeProtocol_smeProtHStateServerListenConfirm(message []byte) {
	_, data := c.parseMessage(message, true)

	var messageProtocolHandshake model.MessageProtocolHandshake
	if err := json.Unmarshal([]byte(data), &messageProtocolHandshake); err != nil {
		logging.Log().Debug(err)
		c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeUnexpectedMessage)
		return
	}

	// any other SME message unmarshals without error but carries no handshake type
	if messageProtocolHandshake.MessageProtocolHandshake.HandshakeType == "" {
		logging.Log().Debug("unexpected message, expected protocol handshake confirm")
		c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeUnexpectedMessage)
		return
	}

	// SHIP 13.4.4.2.3: the confirm must be identical to the select sent before
	selected := c.protocolHandshake()
	selected.MessageProtocolHandshake.HandshakeType = model.ProtocolHandshakeTypeTypeSelect
	if !reflect.DeepEqual(messageProtocolHandshake, selected) {
		logging.Log().Debug("invalid protocol handshake response")
		c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeSelectionMismatch)
		return
	}

	c.stopTimerSafe()

	c.setAndHandleState(model.SmeProtHStateServerOk)
}

func (c *ShipConnection) handshakeProtocol_smeProtHStateClientInit() {
	c.setState(model.SmeProtHStateClientInit, nil)

	protocolHandshake := c.protocolHandshake()
	protocolHandshake.MessageProtocolHandshake.HandshakeType = model.ProtocolHandshakeTypeTypeAnnounceMax

	if err := c.sendShipModel(model.MsgTypeControl, protocolHandshake); err != nil {
		c.endHandshakeWithError(err)
		return
	}

	c.setState(model.SmeProtHStateClientListenChoice, nil)
}

func (c *ShipConnection) handshakeProtocol_smeProtHStateClientListenChoice(message []byte) {
	_, data := c.parseMessage(message, true)

	messageProtocolHandshake := model.MessageProtocolHandshake{}
	if err := json.Unmarshal([]byte(data), &messageProtocolHandshake); err != nil {
		logging.Log().Debug(err)
		c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeUnexpectedMessage)
		return
	}

	msgHandshake := messageProtocolHandshake.MessageProtocolHandshake

	if msgHandshake.HandshakeType != model.ProtocolHandshakeTypeTypeSelect {
		// TC_SHIP_PROT_006: a valid SME message that is not the expected select
		// -> common abort with error=2 (unexpected message). A malformed select
		// (wrong version/format) is a selection mismatch (error=3), handled below.
		logging.Log().Debug("unexpected message, expected protocol handshake select")
		c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeUnexpectedMessage)
		return
	}

	abort := false
	if msgHandshake.Version.Major != 1 {
		logging.Log().Debug("unsupported protocol major version")
		abort = true
	}

	if msgHandshake.Version.Minor != 0 {
		logging.Log().Debug("unsupported protocol minor version")
		abort = true
	}

	if len(msgHandshake.Formats.Format) == 0 {
		logging.Log().Debug("format is missing")
		abort = true
	}

	if len(msgHandshake.Formats.Format) != 1 {
		logging.Log().Debug("unsupported format response")
		abort = true
	}

	if msgHandshake.Formats.Format != nil && msgHandshake.Formats.Format[0] != model.MessageProtocolFormatTypeUTF8 {
		logging.Log().Debug("unsupported format")
		abort = true
	}

	if abort {
		c.abortProtocolHandshake(model.MessageProtocolHandshakeErrorErrorTypeSelectionMismatch)
		return
	}

	c.stopTimerSafe()

	protocolHandshake := c.protocolHandshake()
	protocolHandshake.MessageProtocolHandshake.HandshakeType = model.ProtocolHandshakeTypeTypeSelect

	if err := c.sendShipModel(model.MsgTypeControl, protocolHandshake); err != nil {
		c.endHandshakeWithError(err)
		return
	}

	c.setAndHandleState(model.SmeProtHStateClientOk)
}

func (c *ShipConnection) abortProtocolHandshake(err model.MessageProtocolHandshakeErrorErrorType) {
	c.stopTimerSafe()

	msg := model.MessageProtocolHandshakeError{
		MessageProtocolHandshakeError: model.MessageProtocolHandshakeErrorType{
			Error: err,
		},
	}

	_ = c.sendShipModel(model.MsgTypeControl, msg)

	c.setState(model.SmeStateError, fmt.Errorf("%w with remote SKI %s: %v",
		api.ErrInvalidHandshake, c.remoteSKI, err))

	c.CloseConnection(false, 0, "")
}
