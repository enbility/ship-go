package mdns

import (
	"errors"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/enbility/go-avahi"
	mocks "github.com/enbility/go-avahi/mocks"
	"github.com/enbility/ship-go/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
)

func TestAvahi(t *testing.T) {
	suite.Run(t, new(AvahiSuite))
}

type AvahiSuite struct {
	suite.Suite

	sut                 *AvahiProvider
	avahiMock           *mocks.ServerInterface
	serviceBrowserMock  *mocks.ServiceBrowserInterface
	entryGroupMock      *mocks.EntryGroupInterface
	serviceResolverMock *mocks.ServiceResolverInterface
}

func (a *AvahiSuite) BeforeTest(suiteName, testName string) {
	a.sut = NewAvahiProvider([]int32{1})
	assert.NotNil(a.T(), a.sut)

	a.avahiMock = mocks.NewServerInterface(a.T())
	a.serviceBrowserMock = mocks.NewServiceBrowserInterface(a.T())
	a.entryGroupMock = mocks.NewEntryGroupInterface(a.T())
	a.serviceResolverMock = mocks.NewServiceResolverInterface(a.T())

	a.sut.avServer = a.avahiMock
}

func (a *AvahiSuite) AfterTest(suiteName, testName string) {
}

func processMdnsEntry(elements map[string]string, name, host, service string, addresses []net.IP, port int, remove bool) {
}

func (a *AvahiSuite) Test_Avahi() {
	someError := errors.New("some error")

	a.avahiMock.EXPECT().Setup(mock.Anything).Return(someError).Once()
	success := a.sut.Start(api.PairingModeListener, false, nil)
	assert.False(a.T(), success)

	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Once()
	a.avahiMock.EXPECT().Start().Return().Once()
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, someError).Once()
	a.avahiMock.EXPECT().Shutdown().Return().Once()
	success = a.sut.Start(api.PairingModeListener, false, nil)
	assert.False(a.T(), success)

	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Once()
	a.avahiMock.EXPECT().Start().Return().Once()
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, nil).Once()
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(nil, someError).Once()
	a.avahiMock.EXPECT().Shutdown().Return().Once()
	success = a.sut.Start(api.PairingModeListener, false, nil)
	assert.False(a.T(), success)

	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Once()
	a.avahiMock.EXPECT().Start().Return().Once()
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, nil).Once()
	// Expect two service browsers - one for _ship._tcp and one for _shippairing._tcp
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipPairingZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	success = a.sut.Start(api.PairingModeListener, false, nil)
	assert.True(a.T(), success)

	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once()
	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Return(nil).Once()
	instanceID, err := a.sut.AnnounceService(shipZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.Nil(a.T(), err)
	assert.NotEmpty(a.T(), instanceID)

	a.sut.UnannounceService(instanceID)

	testService := avahi.Service{
		Interface: 0,
		Protocol:  0,
		Name:      "TestService",
		Type:      "_ship._tcp",
		Domain:    "local",
		Host:      "localhost",
		Aprotocol: -1,
		Flags:     0,
	}
	a.avahiMock.EXPECT().ResolveService(
		int32(1), testService.Protocol,
		testService.Name, testService.Type, testService.Domain,
		testService.Aprotocol, testService.Flags).Return(avahi.Service{}, nil).Once()
	err = a.sut.processService(testService, false, processMdnsEntry)
	assert.NotNil(a.T(), err)

	testService = avahi.Service{
		Interface: 1,
		Protocol:  0,
		Name:      "TestService",
		Type:      "_ship._tcp",
		Domain:    "local",
		Host:      "localhost",
		Flags:     0,
	}
	a.avahiMock.EXPECT().ResolveService(
		testService.Interface, testService.Protocol,
		mock.Anything, testService.Type, testService.Domain,
		testService.Aprotocol, testService.Flags).Return(avahi.Service{}, nil).Maybe()
	err = a.sut.processService(testService, false, processMdnsEntry)
	assert.NotNil(a.T(), err)

	err = a.sut.processService(testService, true, processMdnsEntry)
	assert.Nil(a.T(), err)

	err = a.sut.processAddedService(testService, processMdnsEntry)
	assert.NotNil(a.T(), err)
	err = a.sut.processRemovedService(testService, processMdnsEntry)
	assert.Nil(a.T(), err)

	testService.Address = "2001:db8::68"
	err = a.sut.processAddedService(testService, processMdnsEntry)
	assert.Nil(a.T(), err)

	testService.Address = "127.0.0.1"
	err = a.sut.processAddedService(testService, processMdnsEntry)
	assert.Nil(a.T(), err)

	testService = avahi.Service{
		Interface: 1,
		Protocol:  0,
		Name:      "TestService",
		Type:      "_ship._tcp",
		Domain:    "local",
		Aprotocol: -1,
		Flags:     0,
		Address:   "127.0.0.1",
		Txt:       [][]byte{[]byte("txtvers=1"), []byte("ski=133742247331")},
	}
	result := getServiceUniqueKey(testService)
	assert.Equal(a.T(), "TestService-_ship._tcp-local-0-1", result)
	a.avahiMock.EXPECT().ResolveService(
		testService.Interface, testService.Protocol,
		testService.Name, testService.Type, testService.Domain,
		testService.Aprotocol, testService.Flags).Return(avahi.Service{}, nil).Once()

	err = a.sut.processAddedService(testService, processMdnsEntry)
	assert.Nil(a.T(), err)
	assert.Equal(a.T(), "133742247331", a.sut.serviceElements["TestService-_ship._tcp-local-0-1"]["ski"])

	a.sut.ifaceIndexes = []int32{avahi.InterfaceUnspec}
	err = a.sut.processService(testService, false, processMdnsEntry)
	assert.NotNil(a.T(), err)

	a.avahiMock.EXPECT().Shutdown().Return().Once()
	// Two ServiceBrowserFree calls - one for each browser
	a.avahiMock.EXPECT().ServiceBrowserFree(a.serviceBrowserMock).Return().Times(2)
	a.sut.Shutdown()
}

func (a *AvahiSuite) Test_processAddedService_TxtversOrder() {
	a.T().Skip("validateTxtversOrder is temporarily stricken; re-enable once avahi receive-side ordering is handled")

	var cbCalled bool
	cb := func(elements map[string]string, name, host, service string, addresses []net.IP, port int, remove bool) {
		cbCalled = true
	}

	base := avahi.Service{
		Interface: 1,
		Protocol:  0,
		Name:      "TestService",
		Type:      "_ship._tcp",
		Domain:    "local",
		Host:      "localhost",
		Address:   "127.0.0.1",
	}

	// Positive: txtvers=1 leads the record — service is processed normally
	cbCalled = false
	svc := base
	svc.Txt = [][]byte{[]byte("txtvers=1"), []byte("ski=abc123")}
	err := a.sut.processAddedService(svc, cb)
	assert.Nil(a.T(), err)
	assert.True(a.T(), cbCalled)

	// Positive: txtvers=1 is the only TXT entry — valid leading position
	cbCalled = false
	svc = base
	svc.Txt = [][]byte{[]byte("txtvers=1")}
	err = a.sut.processAddedService(svc, cb)
	assert.Nil(a.T(), err)
	assert.True(a.T(), cbCalled)

	// Positive: empty TXT — no ordering constraint applies
	cbCalled = false
	svc = base
	svc.Txt = nil
	err = a.sut.processAddedService(svc, cb)
	assert.Nil(a.T(), err)
	assert.True(a.T(), cbCalled)

	// Negative: txtvers=1 is present but not first — service is rejected
	cbCalled = false
	svc = base
	svc.Txt = [][]byte{[]byte("ski=abc123"), []byte("txtvers=1")}
	err = a.sut.processAddedService(svc, cb)
	assert.NotNil(a.T(), err)
	assert.False(a.T(), cbCalled)

	// Negative: txtvers=1 is absent entirely — service is rejected
	cbCalled = false
	svc = base
	svc.Txt = [][]byte{[]byte("ski=abc123"), []byte("id=test")}
	err = a.sut.processAddedService(svc, cb)
	assert.NotNil(a.T(), err)
	assert.False(a.T(), cbCalled)

	// Negative: wrong version value leads — service is rejected
	cbCalled = false
	svc = base
	svc.Txt = [][]byte{[]byte("txtvers=2"), []byte("ski=abc123")}
	err = a.sut.processAddedService(svc, cb)
	assert.NotNil(a.T(), err)
	assert.False(a.T(), cbCalled)
}

func (a *AvahiSuite) Test_Shutdown() {
	a.sut.Shutdown()
}

func (a *AvahiSuite) Test_ShutdownWaitsForInflightAnnounce() {
	t := a.T()
	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Once()
	a.avahiMock.EXPECT().Start().Return().Once()
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, nil).Once()
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.Anything, mock.Anything, int32(avahi.InterfaceUnspec), int32(avahi.ProtoUnspec),
		shipZeroConfServiceType, shipZeroConfDomain, uint32(0),
	).Return(a.serviceBrowserMock, nil).Once()
	a.Require().True(a.sut.Start(api.PairingModeOff, false, processMdnsEntry))

	commitEntered := make(chan struct{})
	commitReleased := make(chan struct{})
	commitFinished := make(chan struct{})
	releaseCommit := sync.OnceFunc(func() { close(commitReleased) })
	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	a.entryGroupMock.EXPECT().AddService(
		mock.Anything, mock.Anything, mock.Anything,
		"test", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything,
	).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Run(func() {
		close(commitEntered)
		<-commitReleased
		close(commitFinished)
	}).Return(nil).Once()
	a.avahiMock.EXPECT().ServiceBrowserFree(a.serviceBrowserMock).Return().Once()
	groupFreed := make(chan struct{})
	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Run(func(avahi.EntryGroupInterface) {
		select {
		case <-commitFinished:
		default:
			t.Error("Shutdown freed the entry group while Commit was blocked")
		}
		close(groupFreed)
	}).Return().Once()
	a.avahiMock.EXPECT().Shutdown().Run(func() {
		select {
		case <-groupFreed:
		default:
			t.Error("Avahi server shut down before the entry group was freed")
		}
	}).Return().Once()

	announceDone := make(chan struct{})
	var instanceID string
	var announceErr error
	go func() {
		defer close(announceDone)
		instanceID, announceErr = a.sut.AnnounceService(shipZeroConfServiceType, "test", 4729, nil)
	}()

	shutdownStarted := make(chan struct{})
	shutdownDone := make(chan struct{})
	startShutdown := sync.OnceFunc(func() {
		go func() {
			defer close(shutdownDone)
			close(shutdownStarted)
			a.sut.Shutdown()
		}()
	})
	t.Cleanup(func() {
		releaseCommit()
		startShutdown()
		select {
		case <-announceDone:
		case <-time.After(2 * time.Second):
			t.Error("announcement goroutine did not exit")
		}
		select {
		case <-shutdownDone:
		case <-time.After(2 * time.Second):
			t.Error("shutdown goroutine did not exit")
		}
	})

	select {
	case <-commitEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("announcement did not reach Commit")
	}

	// Start shutdown while Commit is blocked and give it a chance to tear
	// down the server if it no longer waits for the in-flight announcement.
	startShutdown()
	<-shutdownStarted
	select {
	case <-shutdownDone:
		t.Fatal("Shutdown returned before Commit was released")
	case <-time.After(100 * time.Millisecond):
	}

	releaseCommit()
	select {
	case <-announceDone:
		a.Require().NoError(announceErr)
		a.Require().NotEmpty(instanceID)
	case <-time.After(2 * time.Second):
		t.Fatal("announcement did not complete")
	}
	select {
	case <-shutdownDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not complete after Commit was released")
	}
}

func (a *AvahiSuite) Test_AnnounceDoesNotBlockUpdateInterfaces() {
	t := a.T()
	newGroupEntered := make(chan struct{})
	newGroupReleased := make(chan struct{})
	releaseNewGroup := sync.OnceFunc(func() { close(newGroupReleased) })
	a.avahiMock.EXPECT().EntryGroupNew().Run(func() {
		close(newGroupEntered)
		<-newGroupReleased
	}).Return(a.entryGroupMock, nil).Once()
	a.entryGroupMock.EXPECT().AddService(
		mock.Anything, mock.Anything, mock.Anything,
		"test", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything,
	).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Return(nil).Once()

	announceDone := make(chan struct{})
	var firstInstanceID string
	var announceErr error
	go func() {
		defer close(announceDone)
		firstInstanceID, announceErr = a.sut.AnnounceService(shipZeroConfServiceType, "test", 4729, nil)
	}()
	var updateDone chan struct{}
	t.Cleanup(func() {
		releaseNewGroup()
		select {
		case <-announceDone:
		case <-time.After(2 * time.Second):
			t.Error("announcement goroutine did not exit")
		}
		if updateDone != nil {
			select {
			case <-updateDone:
			case <-time.After(2 * time.Second):
				t.Error("interface update goroutine did not exit")
			}
		}
	})

	select {
	case <-newGroupEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("announcement did not reach EntryGroupNew")
	}
	updateDone = make(chan struct{})
	go func() {
		defer close(updateDone)
		a.sut.UpdateInterfaces(nil, []int32{2})
	}()
	select {
	case <-updateDone:
	case <-time.After(2 * time.Second):
		t.Fatal("UpdateInterfaces blocked while EntryGroupNew was in flight")
	}

	releaseNewGroup()
	select {
	case <-announceDone:
		a.Require().NoError(announceErr)
		a.Require().NotEmpty(firstInstanceID)
	case <-time.After(2 * time.Second):
		t.Fatal("announcement did not complete")
	}

	// A subsequent announcement must use the new interface regardless of
	// when the in-flight announcement read the interface list.
	nextGroup := mocks.NewEntryGroupInterface(t)
	a.avahiMock.EXPECT().EntryGroupNew().Return(nextGroup, nil).Once()
	nextGroup.EXPECT().AddService(
		int32(2), mock.Anything, mock.Anything,
		"updated", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything,
	).Return(nil).Once()
	nextGroup.EXPECT().Commit().Return(nil).Once()
	_, err := a.sut.AnnounceService(shipZeroConfServiceType, "updated", 4729, nil)
	a.Require().NoError(err)
}

func (a *AvahiSuite) Test_Announce() {
	someError := errors.New("some error")
	a.sut.avServer = a.avahiMock

	a.avahiMock.EXPECT().EntryGroupNew().Return(nil, someError).Once()
	_, err := a.sut.AnnounceService(shipZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.NotNil(a.T(), err)

	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(someError).Once()
	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once() // Cleanup after AddService failure
	_, err = a.sut.AnnounceService(shipZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.NotNil(a.T(), err)

	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Return(someError).Once()
	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once() // Cleanup after Commit failure
	_, err = a.sut.AnnounceService(shipZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.NotNil(a.T(), err)

	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Return(nil).Once()
	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	instanceID2, err := a.sut.AnnounceService(shipZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.Nil(a.T(), err)
	assert.NotEmpty(a.T(), instanceID2)

	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once()
	a.sut.UnannounceService(instanceID2)

	// Test calling UnannounceService on non-existent service
	a.sut.UnannounceService("nonexistent")
}

func (a *AvahiSuite) Test_Announce_Pairing() {
	someError := errors.New("some error")
	a.sut.avServer = a.avahiMock

	a.avahiMock.EXPECT().EntryGroupNew().Return(nil, someError).Once()
	_, err := a.sut.AnnounceService(shipPairingZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.NotNil(a.T(), err)

	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipPairingZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(someError).Once()
	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once() // Cleanup after AddService failure
	_, err = a.sut.AnnounceService(shipPairingZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.NotNil(a.T(), err)

	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipPairingZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Return(someError).Once()
	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once() // Cleanup after Commit failure
	_, err = a.sut.AnnounceService(shipPairingZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.NotNil(a.T(), err)

	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipPairingZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Return(nil).Once()
	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	pairingInstanceID, err := a.sut.AnnounceService(shipPairingZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.Nil(a.T(), err)
	assert.NotEmpty(a.T(), pairingInstanceID)

	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once()
	a.sut.UnannounceService(pairingInstanceID)

	// Test calling UnannounceService on non-existent service
	a.sut.UnannounceService("nonexistent")
}

func (a *AvahiSuite) Test_ReconnectWhileAnnouncementsChange() {
	const serviceCount = 32
	// Keep both workers schedulable even when the test runner defaults to one P.
	if runtime.GOMAXPROCS(0) < 2 {
		previous := runtime.GOMAXPROCS(2)
		defer runtime.GOMAXPROCS(previous)
	}
	provider := a.sut
	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Times(2)
	a.avahiMock.EXPECT().Start().Return().Times(2)
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, nil).Times(2)
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.Anything, mock.Anything, int32(avahi.InterfaceUnspec), int32(avahi.ProtoUnspec),
		shipZeroConfServiceType, shipZeroConfDomain, uint32(0),
	).Return(a.serviceBrowserMock, nil).Times(2)
	a.avahiMock.EXPECT().ServiceBrowserFree(a.serviceBrowserMock).Return().Once()
	a.avahiMock.EXPECT().Shutdown().Return().Once()
	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil)
	a.entryGroupMock.EXPECT().AddService(
		mock.Anything, mock.Anything, mock.Anything,
		"restored", shipPairingZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything,
	).Return(nil).Times(2 * serviceCount)
	a.entryGroupMock.EXPECT().AddService(
		mock.Anything, mock.Anything, mock.Anything,
		"temporary", shipPairingZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything,
	).Return(nil).Times(serviceCount)
	a.entryGroupMock.EXPECT().Commit().Return(nil)

	// Start publishing and removing services once reconnect frees the first
	// stale entry group, while the remaining groups still need restoring.
	var startWrites sync.Once
	writerReady := make(chan struct{})
	writesDone := make(chan error, 1)
	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Run(func(avahi.EntryGroupInterface) {
		startWrites.Do(func() {
			go func() {
				defer close(writesDone)
				close(writerReady)
				for range serviceCount {
					instanceID, err := provider.AnnounceService(shipPairingZeroConfServiceType, "temporary", 4729, nil)
					if err == nil {
						err = provider.UnannounceService(instanceID)
					}
					if err != nil {
						writesDone <- err
						return
					}
				}
			}()
			<-writerReady
		})
	}).Return()

	a.Require().True(provider.Start(api.PairingModeOff, true, processMdnsEntry))
	defer provider.Shutdown()
	defer startWrites.Do(func() {}) // Cleanup must not start the writer if reconnect never did.
	for range serviceCount {
		_, err := provider.AnnounceService(shipPairingZeroConfServiceType, "restored", 4729, nil)
		a.Require().NoError(err)
	}

	provider.attemptReconnect(processMdnsEntry, nil)
	select {
	case err := <-writesDone:
		a.Require().NoError(err)
	case <-time.After(2 * time.Second):
		a.T().Fatal("concurrent announcement changes did not complete")
	}
}

func (a *AvahiSuite) Test_Avahi_Reconnect() {
	// As we do not have an Avahi server running for automated testing
	// these tests are very limited
	cb := func(elements map[string]string, name, host, service string, addresses []net.IP, port int, remove bool) {
		assert.NotEqual(a.T(), "", name)
	}

	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Once()
	a.avahiMock.EXPECT().Start().Return().Once()
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, nil).Once()
	// Expect two service browsers - one for _ship._tcp and one for _shippairing._tcp
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipPairingZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	available := a.sut.Start(api.PairingModeListener, true, cb)
	assert.True(a.T(), available)

	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Return(nil).Once()
	_, err := a.sut.AnnounceService(shipZeroConfServiceType, "dummytest", 4289, []string{"more=more"})
	assert.Nil(a.T(), err)

	// a.avahiMock.EXPECT().Shutdown().Return().Once()
	// a.sut.avServer.Shutdown()
	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Once()
	a.avahiMock.EXPECT().Start().Return().Once()
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, nil).Once()
	// Expect two service browsers on reconnect
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipPairingZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	a.avahiMock.EXPECT().EntryGroupNew().Return(a.entryGroupMock, nil).Once()
	a.entryGroupMock.EXPECT().AddService(mock.Anything, mock.Anything, mock.Anything, "dummytest", shipZeroConfServiceType, shipZeroConfDomain, "", mock.Anything, mock.Anything).Return(nil).Once()
	a.entryGroupMock.EXPECT().Commit().Return(nil).Once()
	// Announce now frees the old entry group after committing the new one (create-then-swap)
	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once()
	a.sut.avahiCallback(avahi.Disconnected)

	// wait, as the cb will be invoked async
	time.Sleep(time.Second * 2)

	a.sut.mux.Lock()
	assert.NotNil(a.T(), a.sut.avServer)
	a.sut.mux.Unlock()

	a.avahiMock.EXPECT().EntryGroupFree(a.entryGroupMock).Return().Once()
	a.avahiMock.EXPECT().Shutdown().Return().Once()
	// Two ServiceBrowserFree calls - one for each browser
	a.avahiMock.EXPECT().ServiceBrowserFree(a.serviceBrowserMock).Return().Times(2)
	a.sut.Shutdown()

	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Once()
	a.avahiMock.EXPECT().Start().Return().Once()
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, nil).Once()
	// Expect two service browsers after shutdown and restart
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipPairingZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	available = a.sut.Start(api.PairingModeListener, true, cb)
	assert.True(a.T(), available)
	a.sut.mux.Lock()
	assert.NotNil(a.T(), a.sut.avServer)
	a.sut.mux.Unlock()

	a.avahiMock.EXPECT().Shutdown().Return().Once()
	// Two ServiceBrowserFree calls - one for each browser
	a.avahiMock.EXPECT().ServiceBrowserFree(a.serviceBrowserMock).Return().Times(2)
	a.sut.Shutdown()

	a.avahiMock.EXPECT().Shutdown().Return().Once()
	a.sut.Shutdown()
}

func (a *AvahiSuite) Test_chanListener() {
	// As we do not have an Avahi server running for automated testing
	// these tests are very limited
	cb := func(elements map[string]string, name, host, service string, addresses []net.IP, port int, remove bool) {
		assert.NotEqual(a.T(), "", name)
	}

	a.avahiMock.EXPECT().Setup(mock.Anything).Return(nil).Once()
	a.avahiMock.EXPECT().Start().Return().Once()
	a.avahiMock.EXPECT().GetAPIVersion().Return(0, nil).Once()
	// Expect two service browsers - one for _ship._tcp and one for _shippairing._tcp
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	a.avahiMock.EXPECT().ServiceBrowserNew(
		mock.AnythingOfType("chan avahi.Service"),
		mock.AnythingOfType("chan avahi.Service"),
		int32(-1), int32(-1),
		shipPairingZeroConfServiceType, shipZeroConfDomain,
		uint32(0)).Return(a.serviceBrowserMock, nil).Once()
	available := a.sut.Start(api.PairingModeListener, true, cb)
	assert.True(a.T(), available)

	time.Sleep(time.Second * 1)

	testService := avahi.Service{
		Interface: 1,
		Protocol:  0,
		Name:      "TestService",
		Type:      "_ship._tcp",
		Domain:    "local",
		Host:      "localhost",
		Aprotocol: -1,
		Flags:     0,
		Address:   "127.0.0.1",
	}
	a.avahiMock.EXPECT().ResolveService(
		testService.Interface, testService.Protocol,
		testService.Name, testService.Type, testService.Domain,
		testService.Aprotocol, testService.Flags).Return(testService, nil).Once()
	a.sut.addServiceChan <- testService
	time.Sleep(time.Second * 1)
	a.sut.muxEl.Lock()
	assert.Equal(a.T(), 1, len(a.sut.serviceElements))
	a.sut.muxEl.Unlock()

	a.sut.removeServiceChan <- testService
	time.Sleep(time.Second * 1)

	a.avahiMock.EXPECT().Shutdown().Return().Once()
	// Two ServiceBrowserFree calls - one for each browser
	a.avahiMock.EXPECT().ServiceBrowserFree(a.serviceBrowserMock).Return().Times(2)
	a.sut.Shutdown()
}
