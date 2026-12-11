package ship

import (
	"encoding/json"
	"sync"
	"testing"

	"github.com/enbility/ship-go/mocks"
	"github.com/enbility/ship-go/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
)

func TestProServerSuite(t *testing.T) {
	suite.Run(t, new(ProServerSuite))
}

// lastProtocolError decodes the last sent frame as a protocol handshake error
// and returns its error type, for asserting the SHIP-mandated abort error codes.
// SHIP 13.4.4.2.1 wraps the error number in the root tag
// "messageProtocolHandshakeError", so a frame without that envelope fails.
func (s *ProServerSuite) lastProtocolError() model.MessageProtocolHandshakeErrorErrorType {
	_, data := s.sut.parseMessage(s.lastMessage(), true)

	var root map[string]json.RawMessage
	assert.Nil(s.T(), json.Unmarshal(data, &root))
	assert.Contains(s.T(), root, "messageProtocolHandshakeError", "the abort must use the SHIP envelope")

	var msg model.MessageProtocolHandshakeError
	assert.Nil(s.T(), json.Unmarshal(data, &msg))
	return msg.MessageProtocolHandshakeError.Error
}

type ProServerSuite struct {
	suite.Suite

	mockWSWrite  *mocks.WebsocketDataWriterInterface
	mockShipInfo *mocks.ShipConnectionInfoProviderInterface

	sut *ShipConnection

	sentMessage     []byte
	wsReturnFailure error

	currentTestName string

	mux sync.Mutex
}

func (s *ProServerSuite) lastMessage() []byte {
	s.mux.Lock()
	defer s.mux.Unlock()

	return s.sentMessage
}

func (s *ProServerSuite) BeforeTest(suiteName, testName string) {
	s.mux.Lock()
	s.sentMessage = nil
	s.wsReturnFailure = nil
	s.currentTestName = testName
	s.mux.Unlock()

	s.mockWSWrite = mocks.NewWebsocketDataWriterInterface(s.T())
	s.mockWSWrite.EXPECT().InitDataProcessing(mock.Anything).Return().Maybe()
	s.mockWSWrite.EXPECT().IsDataConnectionClosed().Return(false, nil).Maybe()
	s.mockWSWrite.EXPECT().CloseDataConnection(mock.Anything, mock.Anything).Return().Maybe()
	s.mockWSWrite.
		EXPECT().
		WriteMessageToWebsocketConnection(mock.Anything).
		RunAndReturn(func(msg []byte) error {
			s.mux.Lock()
			defer s.mux.Unlock()

			if s.currentTestName != testName {
				return nil
			}

			s.sentMessage = msg

			return s.wsReturnFailure
		}).
		Maybe()

	s.mockShipInfo = mocks.NewShipConnectionInfoProviderInterface(s.T())
	s.mockShipInfo.EXPECT().HandleShipHandshakeStateUpdate(mock.Anything, mock.Anything).Return().Maybe()
	s.mockShipInfo.EXPECT().IsRemoteServiceForSKIPaired(mock.Anything).Return(true).Maybe()
	s.mockShipInfo.EXPECT().HandleConnectionClosed(mock.Anything, mock.Anything).Return().Maybe()

	s.sut = NewConnectionHandler(s.mockShipInfo, s.mockWSWrite, ShipRoleServer, "LocalShipID", "RemoveDevice", "RemoteShipID")
}

func (s *ProServerSuite) AfterTest(suiteName, testName string) {
	// Close the connection which will properly stop timers and wait for completion
	s.sut.CloseConnection(false, 4001, "test cleanup")
}

func (s *ProServerSuite) Test_Init() {
	s.sut.setState(model.SmeHelloStateOk, nil)

	s.sut.handleState(false, nil)

	assert.Equal(s.T(), true, s.sut.handshakeTimerRunning)

	// the state goes from smeHelloStateOk to smeProtHStateServerInit to smeProtHStateServerListenProposal
	assert.Equal(s.T(), model.SmeProtHStateServerListenProposal, s.sut.getState())
	assert.Nil(s.T(), s.lastMessage())
}

func (s *ProServerSuite) Test_ListenProposal() {
	s.sut.setState(model.SmeProtHStateServerListenProposal, nil)

	protMsg := model.MessageProtocolHandshake{
		MessageProtocolHandshake: model.MessageProtocolHandshakeType{
			HandshakeType: model.ProtocolHandshakeTypeTypeAnnounceMax,
			Version:       model.Version{Major: 1, Minor: 0},
			Formats: model.MessageProtocolFormatsType{
				Format: []model.MessageProtocolFormatType{model.MessageProtocolFormatTypeUTF8},
			},
		},
	}

	msg, err := s.sut.shipMessage(model.MsgTypeControl, protMsg)
	assert.Nil(s.T(), err)
	assert.NotNil(s.T(), msg)

	s.sut.handleState(false, msg)

	assert.Equal(s.T(), true, s.sut.handshakeTimerRunning)

	assert.Equal(s.T(), model.SmeProtHStateServerListenConfirm, s.sut.getState())
	assert.NotNil(s.T(), s.lastMessage())
}

// TC_SHIP_PROT_005: a valid SME message other than the expected announceMax
// (here: a select) must trigger the common abort with error=2 (unexpected message).
func (s *ProServerSuite) Test_ListenProposal_Failure() {
	s.sut.setState(model.SmeProtHStateServerListenProposal, nil)

	protMsg := model.MessageProtocolHandshake{
		MessageProtocolHandshake: model.MessageProtocolHandshakeType{
			HandshakeType: model.ProtocolHandshakeTypeTypeSelect,
		},
	}

	msg, err := s.sut.shipMessage(model.MsgTypeControl, protMsg)
	assert.Nil(s.T(), err)
	assert.NotNil(s.T(), msg)

	s.sut.handleState(false, msg)

	assert.Equal(s.T(), false, s.sut.handshakeTimerRunning)

	assert.Equal(s.T(), model.SmeStateError, s.sut.getState())
	assert.Equal(s.T(), model.MessageProtocolHandshakeErrorErrorTypeUnexpectedMessage, s.lastProtocolError())
}

// TC_SHIP_PROT_003: if no protocol handshake arrives within the wait timer, the
// server executes the common abort with error=1 (timeout) and closes.
func (s *ProServerSuite) Test_ListenProposal_Timeout() {
	s.sut.setState(model.SmeProtHStateServerListenProposal, nil)

	s.sut.handleState(true, nil)

	assert.Equal(s.T(), model.SmeStateError, s.sut.getState())
	assert.Equal(s.T(), model.MessageProtocolHandshakeErrorErrorTypeTimeout, s.lastProtocolError())
}

func (s *ProServerSuite) Test_ListenConfirm() {
	s.sut.setState(model.SmeProtHStateServerListenConfirm, nil)

	protMsg := model.MessageProtocolHandshake{
		MessageProtocolHandshake: model.MessageProtocolHandshakeType{
			HandshakeType: model.ProtocolHandshakeTypeTypeSelect,
			Version:       model.Version{Major: 1, Minor: 0},
			Formats: model.MessageProtocolFormatsType{
				Format: []model.MessageProtocolFormatType{model.MessageProtocolFormatTypeUTF8},
			},
		},
	}

	msg, err := s.sut.shipMessage(model.MsgTypeControl, protMsg)
	assert.Nil(s.T(), err)
	assert.NotNil(s.T(), msg)

	s.sut.handleState(false, msg)

	assert.Equal(s.T(), false, s.sut.handshakeTimerRunning)

	// state smeProtHStateServerOk directly goes to smePinStateCheckInit to smePinStateCheckListen
	assert.Equal(s.T(), model.SmePinStateCheckListen, s.sut.getState())
	assert.NotNil(s.T(), s.lastMessage())
}

func (s *ProServerSuite) Test_ListenConfirm_Failures() {
	s.sut.setState(model.SmeProtHStateServerListenConfirm, nil)

	protMsg := model.MessageProtocolHandshake{
		MessageProtocolHandshake: model.MessageProtocolHandshakeType{
			HandshakeType: model.ProtocolHandshakeTypeTypeAnnounceMax,
		},
	}

	msg, err := s.sut.shipMessage(model.MsgTypeControl, protMsg)
	assert.Nil(s.T(), err)
	assert.NotNil(s.T(), msg)

	s.sut.handleState(false, msg)

	assert.Equal(s.T(), false, s.sut.handshakeTimerRunning)

	assert.Equal(s.T(), model.SmeStateError, s.sut.getState())
	assert.NotNil(s.T(), s.lastMessage())
}

// SHIP 13.4.4.2.3: a confirm that differs from the sent select is a selection mismatch
func (s *ProServerSuite) Test_ListenConfirm_Mismatch() {
	s.sut.setState(model.SmeProtHStateServerListenConfirm, nil)

	protMsg := model.MessageProtocolHandshake{
		MessageProtocolHandshake: model.MessageProtocolHandshakeType{
			HandshakeType: model.ProtocolHandshakeTypeTypeSelect,
			Version:       model.Version{Major: 1, Minor: 1},
			Formats: model.MessageProtocolFormatsType{
				Format: []model.MessageProtocolFormatType{model.MessageProtocolFormatTypeUTF8},
			},
		},
	}

	msg, err := s.sut.shipMessage(model.MsgTypeControl, protMsg)
	assert.Nil(s.T(), err)

	s.sut.handleState(false, msg)

	assert.Equal(s.T(), model.SmeStateError, s.sut.getState())
	assert.Equal(s.T(), model.MessageProtocolHandshakeErrorErrorTypeSelectionMismatch, s.lastProtocolError())
}

// SHIP 13.4.4.2.3: a message that is no protocol handshake message is an unexpected message
func (s *ProServerSuite) Test_ListenConfirm_UnexpectedMessage() {
	s.sut.setState(model.SmeProtHStateServerListenConfirm, nil)

	pinState := model.ConnectionPinState{
		ConnectionPinState: model.ConnectionPinStateType{
			PinState: model.PinStateTypeNone,
		},
	}

	msg, err := s.sut.shipMessage(model.MsgTypeControl, pinState)
	assert.Nil(s.T(), err)

	s.sut.handleState(false, msg)

	assert.Equal(s.T(), model.SmeStateError, s.sut.getState())
	assert.Equal(s.T(), model.MessageProtocolHandshakeErrorErrorTypeUnexpectedMessage, s.lastProtocolError())
}

// Test for JSON unmarshal error in handshakeProtocol_smeProtHStateServerListenProposal
func (s *ProServerSuite) Test_ListenProposal_JSONError() {
	s.sut.setState(model.SmeProtHStateServerListenProposal, nil)

	// Send invalid JSON that will cause unmarshal error
	invalidMessage := []byte{model.MsgTypeControl, 0x00, 0x00, 0x00, 'i', 'n', 'v', 'a', 'l', 'i', 'd'}

	s.sut.handleState(false, invalidMessage)

	assert.Equal(s.T(), false, s.sut.handshakeTimerRunning)
	assert.Equal(s.T(), model.SmeStateError, s.sut.getState())
}

// Test for sendShipModel error in handshakeProtocol_smeProtHStateServerListenProposal
func (s *ProServerSuite) Test_ListenProposal_SendError() {
	s.sut.setState(model.SmeProtHStateServerListenProposal, nil)

	// Clear existing mock expectations
	s.mockWSWrite.ExpectedCalls = nil
	s.mockWSWrite.Calls = nil

	// Set up basic mocks without write expectation
	s.mockWSWrite.EXPECT().InitDataProcessing(mock.Anything).Return().Maybe()
	s.mockWSWrite.EXPECT().IsDataConnectionClosed().Return(false, nil).Maybe()
	s.mockWSWrite.EXPECT().CloseDataConnection(mock.Anything, mock.Anything).Return().Maybe()

	// Make WriteMessageToWebsocketConnection fail
	s.mux.Lock()
	s.wsReturnFailure = assert.AnError
	s.mux.Unlock()

	s.mockWSWrite.EXPECT().WriteMessageToWebsocketConnection(mock.Anything).Return(assert.AnError).Once()

	protMsg := model.MessageProtocolHandshake{
		MessageProtocolHandshake: model.MessageProtocolHandshakeType{
			HandshakeType: model.ProtocolHandshakeTypeTypeAnnounceMax,
			Version:       model.Version{Major: 1, Minor: 0},
			Formats: model.MessageProtocolFormatsType{
				Format: []model.MessageProtocolFormatType{model.MessageProtocolFormatTypeUTF8},
			},
		},
	}

	msg, err := s.sut.shipMessage(model.MsgTypeControl, protMsg)
	assert.Nil(s.T(), err)
	assert.NotNil(s.T(), msg)

	s.sut.handleState(false, msg)

	assert.Equal(s.T(), false, s.sut.handshakeTimerRunning)
	assert.Equal(s.T(), model.SmeStateError, s.sut.getState())
}

// Test for JSON unmarshal error in handshakeProtocol_smeProtHStateServerListenConfirm
func (s *ProServerSuite) Test_ListenConfirm_JSONError() {
	s.sut.setState(model.SmeProtHStateServerListenConfirm, nil)

	// Send invalid JSON that will cause unmarshal error
	invalidMessage := []byte{model.MsgTypeControl, 0x00, 0x00, 0x00, 'i', 'n', 'v', 'a', 'l', 'i', 'd'}

	s.sut.handleState(false, invalidMessage)

	assert.Equal(s.T(), false, s.sut.handshakeTimerRunning)
	assert.Equal(s.T(), model.SmeStateError, s.sut.getState())
	assert.NotNil(s.T(), s.lastMessage())
}
