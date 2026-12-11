package mdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/enbility/ship-go/api"
	"github.com/enbility/zeroconf/v3"
	zapi "github.com/enbility/zeroconf/v3/api"
	zmocks "github.com/enbility/zeroconf/v3/mocks"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

func TestZeroconf(t *testing.T) {
	suite.Run(t, new(ZeroconfSuite))
}

type ZeroconfSuite struct {
	suite.Suite

	sut *ZeroconfProvider

	mux sync.Mutex
}

func (z *ZeroconfSuite) BeforeTest(suiteName, testName string) {
	z.sut = NewZeroconfProvider([]net.Interface{})
}

func (z *ZeroconfSuite) AfterTest(suiteName, testName string) {
	z.sut.Shutdown()
}

type mDNSEntry struct {
	elements   map[string]string
	name, host string
	service    string
	addresses  []net.IP
	port       int
}

func searchElement(list []mDNSEntry, name string) (mDNSEntry, bool) {
	for _, item := range list {
		if item.name == name {
			return item, true
		}
	}
	return mDNSEntry{}, false
}

func (z *ZeroconfSuite) Test_Shutdown() {
	z.sut.Shutdown()
}

// Test_DuplicateStart verifies that calling Start() twice without Shutdown
// does not launch a second chanListener goroutine.
func (z *ZeroconfSuite) Test_DuplicateStart() {
	cb := func(elements map[string]string, name, host, serviceType string, addresses []net.IP, port int, remove bool) {
	}

	z.sut.Start(api.PairingModeBoth, false, cb)
	time.Sleep(50 * time.Millisecond)
	goroutinesAfterFirst := runtime.NumGoroutine()

	// Second Start should be a no-op
	z.sut.Start(api.PairingModeBoth, false, cb)
	time.Sleep(50 * time.Millisecond)
	goroutinesAfterSecond := runtime.NumGoroutine()

	// Goroutine count should not grow
	assert.LessOrEqual(z.T(), goroutinesAfterSecond, goroutinesAfterFirst+1,
		"duplicate Start() should not launch additional goroutines")
}

// Test_RestartAfterShutdown verifies that Start->Shutdown->Start->Shutdown works
// and the provider is functional after restart.
func (z *ZeroconfSuite) Test_RestartAfterShutdown() {
	var addedEntries []mDNSEntry
	cb := func(elements map[string]string, name, host, serviceType string, addresses []net.IP, port int, remove bool) {
		z.mux.Lock()
		if !remove {
			addedEntries = append(addedEntries, mDNSEntry{elements: elements, name: name, host: host, addresses: addresses, port: port})
		}
		z.mux.Unlock()
	}

	// First cycle
	z.sut.Start(api.PairingModeBoth, false, cb)
	_, err := z.sut.AnnounceService(shipZeroConfServiceType, "restart-test-1", 4290, []string{"txtvers=1", "test=1"})
	assert.Nil(z.T(), err)
	time.Sleep(2 * time.Second)
	z.sut.Shutdown()

	// Reset entries
	z.mux.Lock()
	addedEntries = nil
	z.mux.Unlock()

	// Second cycle - must work
	z.sut.Start(api.PairingModeBoth, false, cb)
	_, err = z.sut.AnnounceService(shipZeroConfServiceType, "restart-test-2", 4291, []string{"txtvers=1", "test=2"})
	assert.Nil(z.T(), err)
	time.Sleep(2 * time.Second)

	z.mux.Lock()
	_, found := searchElement(addedEntries, "restart-test-2")
	z.mux.Unlock()
	assert.True(z.T(), found, "should discover service announced after restart")
}

// Test_GoroutineLeakOnShutdown verifies that goroutines are properly cleaned up
// after multiple Start->Shutdown cycles on the same provider instance.
func (z *ZeroconfSuite) Test_GoroutineLeakOnShutdown() {
	cb := func(elements map[string]string, name, host, serviceType string, addresses []net.IP, port int, remove bool) {
	}

	// Use a single provider across multiple cycles (this is what triggers the leak)
	provider := NewZeroconfProvider([]net.Interface{})

	baseline := runtime.NumGoroutine()
	var goroutinesPerCycle []int

	// Run 5 Start/Shutdown cycles on the same instance
	for i := 0; i < 5; i++ {
		provider.Start(api.PairingModeBoth, false, cb)

		// Announce to ensure Browse goroutines are fully active
		_, _ = provider.AnnounceService(shipZeroConfServiceType, fmt.Sprintf("leak-test-%d", i), 4292+i, []string{"txtvers=1", "test=leak"})
		time.Sleep(1 * time.Second)

		provider.Shutdown()
		time.Sleep(500 * time.Millisecond)

		goroutinesPerCycle = append(goroutinesPerCycle, runtime.NumGoroutine())
	}

	// Allow goroutines time to exit
	time.Sleep(3 * time.Second)

	final := runtime.NumGoroutine()
	growth := final - baseline

	z.T().Logf("Goroutines: baseline=%d, per-cycle=%v, final=%d, growth=%d",
		baseline, goroutinesPerCycle, final, growth)

	// Goroutine count should not grow across cycles
	assert.LessOrEqual(z.T(), growth, 2,
		"goroutine count should not grow significantly after Start/Shutdown cycles")

	// Clean up for AfterTest (z.sut is the default, not our provider)
	z.sut = provider
}

func (z *ZeroconfSuite) Test_ZeroConf() {
	var addedEntries, removedEntries []mDNSEntry

	cb := func(elements map[string]string, name, host string, service string, addresses []net.IP, port int, remove bool) {
		// we expect at least one entry
		assert.NotEqual(z.T(), "", name)

		entry := mDNSEntry{
			elements:  elements,
			name:      name,
			host:      host,
			service:   service,
			addresses: addresses,
			port:      port,
		}

		z.mux.Lock()
		if remove {
			removedEntries = append(removedEntries, entry)
		} else {
			addedEntries = append(addedEntries, entry)
		}
		z.mux.Unlock()
	}

	boolV := z.sut.Start(api.PairingModeListener, false, cb)
	assert.Equal(z.T(), true, boolV)

	boolV = z.sut.Start(api.PairingModeListener, false, cb)
	assert.Equal(z.T(), true, boolV)

	instanceID, err := z.sut.AnnounceService(shipZeroConfServiceType, "dummytest", 4289, []string{"txtvers=1", "more=more"})
	assert.Nil(z.T(), err)
	assert.NotEmpty(z.T(), instanceID)

	time.Sleep(time.Second * 2)

	z.mux.Lock()
	_, found := searchElement(addedEntries, "dummytest")
	z.mux.Unlock()
	assert.Equal(z.T(), true, found)

	z.sut.UnannounceService(instanceID)

	time.Sleep(time.Second * 2)

	z.mux.Lock()
	_, found = searchElement(removedEntries, "dummytest")
	z.mux.Unlock()
	assert.Equal(z.T(), true, found)

	instanceID2, err := z.sut.AnnounceService(shipZeroConfServiceType, "test", 4289, []string{"txtvers=1", "test=test"})
	assert.Nil(z.T(), err)
	assert.NotEmpty(z.T(), instanceID2)

	time.Sleep(time.Second * 2)

	z.mux.Lock()
	_, found = searchElement(addedEntries, "test")
	z.mux.Unlock()
	assert.Equal(z.T(), true, found)

	z.sut.UnannounceService(instanceID2)

	time.Sleep(time.Second * 2)

	z.mux.Lock()
	_, found = searchElement(removedEntries, "test")
	z.mux.Unlock()
	assert.Equal(z.T(), true, found)

	_, err = z.sut.AnnounceService(shipZeroConfServiceType, "", 4289, []string{"txtvers=1", "test=test"})
	assert.NotNil(z.T(), err)

	z.sut.UnannounceService("nonexistent")
}

func (z *ZeroconfSuite) Test_ZeroConf_Pairing() {
	var addedEntries, removedEntries []mDNSEntry

	cb := func(elements map[string]string, name, host string, service string, addresses []net.IP, port int, remove bool) {
		// we expect at least one entry
		assert.NotEqual(z.T(), "", name)

		entry := mDNSEntry{
			elements:  elements,
			name:      name,
			host:      host,
			service:   service,
			addresses: addresses,
			port:      port,
		}

		z.mux.Lock()
		if remove {
			removedEntries = append(removedEntries, entry)
		} else {
			addedEntries = append(addedEntries, entry)
		}
		z.mux.Unlock()
	}

	boolV := z.sut.Start(api.PairingModeListener, false, cb)
	assert.Equal(z.T(), true, boolV)

	pairingInstanceID, err := z.sut.AnnounceService(shipPairingZeroConfServiceType, "dummytest", 4289, []string{"txtvers=1", "more=more"})
	assert.Nil(z.T(), err)
	assert.NotEmpty(z.T(), pairingInstanceID)

	time.Sleep(time.Second * 2)

	z.mux.Lock()
	_, found := searchElement(addedEntries, "dummytest")
	z.mux.Unlock()
	assert.Equal(z.T(), true, found)

	z.sut.UnannounceService(pairingInstanceID)

	time.Sleep(time.Second * 2)

	z.mux.Lock()
	_, found = searchElement(removedEntries, "dummytest")
	z.mux.Unlock()
	assert.Equal(z.T(), true, found)

	pairingInstanceID2, err := z.sut.AnnounceService(shipPairingZeroConfServiceType, "test", 4289, []string{"txtvers=1", "test=test"})
	assert.Nil(z.T(), err)
	assert.NotEmpty(z.T(), pairingInstanceID2)

	time.Sleep(time.Second * 2)

	z.mux.Lock()
	_, found = searchElement(addedEntries, "test")
	z.mux.Unlock()
	assert.Equal(z.T(), true, found)

	z.sut.UnannounceService(pairingInstanceID2)

	time.Sleep(time.Second * 2)

	z.mux.Lock()
	_, found = searchElement(removedEntries, "test")
	z.mux.Unlock()
	assert.Equal(z.T(), true, found)

	_, err = z.sut.AnnounceService(shipPairingZeroConfServiceType, "", 4289, []string{"txtvers=1", "test=test"})
	assert.NotNil(z.T(), err)

	z.sut.UnannounceService("nonexistent")
}

type mockPacket struct {
	data    []byte
	ifIndex int
	src     net.Addr
}

func configureMockClientConn(t *testing.T, conn *zmocks.MockPacketConn, inbound <-chan mockPacket, querySeen chan<- struct{}) {
	t.Helper()

	conn.EXPECT().ReadFrom(mock.Anything).RunAndReturn(func(b []byte) (int, int, net.Addr, error) {
		packet, ok := <-inbound
		if !ok {
			return 0, 0, nil, errors.New("closed")
		}

		copy(b, packet.data)
		return len(packet.data), packet.ifIndex, packet.src, nil
	}).Maybe()

	conn.EXPECT().WriteTo(mock.Anything, mock.AnythingOfType("int"), mock.Anything).RunAndReturn(
		func(b []byte, ifIndex int, dst net.Addr) (int, error) {
			select {
			case querySeen <- struct{}{}:
			default:
			}
			return len(b), nil
		}).Maybe()

	conn.EXPECT().Close().RunAndReturn(func() error {
		return nil
	}).Maybe()
}

func configureMockServerConn(t *testing.T, conn *zmocks.MockPacketConn, clientInbounds []chan mockPacket) {
	t.Helper()

	serverInbound := make(chan mockPacket, 1)

	conn.EXPECT().ReadFrom(mock.Anything).RunAndReturn(func(b []byte) (int, int, net.Addr, error) {
		packet, ok := <-serverInbound
		if !ok {
			return 0, 0, nil, errors.New("closed")
		}

		copy(b, packet.data)
		return len(packet.data), packet.ifIndex, packet.src, nil
	}).Maybe()

	conn.EXPECT().WriteTo(mock.Anything, mock.AnythingOfType("int"), mock.Anything).RunAndReturn(
		func(b []byte, ifIndex int, dst net.Addr) (int, error) {
			packet := mockPacket{
				data:    append([]byte(nil), b...),
				ifIndex: ifIndex,
				src:     &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 5353},
			}
			for _, inbound := range clientInbounds {
				inbound <- packet
			}
			return len(b), nil
		}).Maybe()

	conn.EXPECT().Close().RunAndReturn(func() error {
		close(serverInbound)
		return nil
	}).Maybe()
}

type MockZeroconfFactory struct {
	connFactory       zapi.ConnectionFactory
	interfaceProvider zapi.InterfaceProvider
}

func (f *MockZeroconfFactory) Register(serviceName, serviceType, domain string, port int, txt []string, ifaces []net.Interface) (ZeroconfServerInterface, error) {
	opts := []zeroconf.ServerOption{zeroconf.TTL(120), zeroconf.WithServerConnFactory(f.connFactory), zeroconf.WithServerInterfaceProvider(f.interfaceProvider)}
	return zeroconf.Register(serviceName, serviceType, domain, port, txt, ifaces, opts...)
}

func (f *MockZeroconfFactory) Browse(ctx context.Context, service, domain string, entries, removed chan<- *zeroconf.ServiceEntry, opts ...zeroconf.ClientOption) error {
	additionalOpts := []zeroconf.ClientOption{zeroconf.WithClientConnFactory(f.connFactory), zeroconf.WithClientInterfaceProvider(f.interfaceProvider)}
	opts = append(opts, additionalOpts...)
	return zeroconf.Browse(ctx, service, domain, entries, removed, opts...)
}

func TestZeroconf_WithMockConnections(t *testing.T) {
	// SHIP and pairing each open a browser and receive their own copy of
	// every multicast packet sent by an announcing server.
	clientInbounds := make([]chan mockPacket, 2)
	querySignals := make([]chan struct{}, len(clientInbounds))
	clientConns := make([]*zmocks.MockPacketConn, len(clientInbounds))
	for i := range clientConns {
		clientInbounds[i] = make(chan mockPacket, 32)
		querySignals[i] = make(chan struct{}, 1)
		clientConns[i] = zmocks.NewMockPacketConn(t)
		configureMockClientConn(t, clientConns[i], clientInbounds[i], querySignals[i])
	}

	factory := zmocks.NewMockConnectionFactory(t)

	var factoryMu sync.Mutex
	createIPv4Calls := 0

	factory.EXPECT().CreateIPv4Conn(mock.Anything).RunAndReturn(func(ifaces []net.Interface) (zapi.PacketConn, error) {
		factoryMu.Lock()
		defer factoryMu.Unlock()

		if createIPv4Calls < len(clientConns) {
			conn := clientConns[createIPv4Calls]
			createIPv4Calls++
			return conn, nil
		}

		serverConn := zmocks.NewMockPacketConn(t)
		configureMockServerConn(t, serverConn, clientInbounds)
		return serverConn, nil
	}).Times(len(clientConns) + 2)

	factory.EXPECT().CreateIPv6Conn(mock.Anything).Return(nil, errors.New("IPv6 unavailable")).Times(len(clientConns) + 2)

	mockFactory := MockZeroconfFactory{
		connFactory:       factory,
		interfaceProvider: nil,
	}
	sut := &ZeroconfProvider{
		ifaces:           nil,
		instanceServers:  make(map[string]ZeroconfServerInterface),
		instanceCounter:  0,
		serviceInstances: make(map[string]*zeroconfInstanceData),
		serverFactory:    &mockFactory,
	}
	t.Cleanup(func() {
		sut.Shutdown()
		for _, inbound := range clientInbounds {
			close(inbound)
		}
	})

	var mux sync.Mutex
	var addedEntries, removedEntries []mDNSEntry

	cb := func(elements map[string]string, name, host, serviceType string, addresses []net.IP, port int, remove bool) {
		entry := mDNSEntry{
			elements:  elements,
			name:      name,
			host:      host,
			service:   serviceType,
			addresses: addresses,
			port:      port,
		}

		mux.Lock()
		defer mux.Unlock()
		if remove {
			removedEntries = append(removedEntries, entry)
		} else {
			addedEntries = append(addedEntries, entry)
		}
	}

	require.True(t, sut.Start(api.PairingModeListener, false, cb))

	for _, querySeen := range querySignals {
		require.Eventually(t, func() bool {
			select {
			case <-querySeen:
				return true
			default:
				return false
			}
		}, 3*time.Second, 20*time.Millisecond, "browse client did not start querying over the mocked connection")
	}

	instanceID, err := sut.AnnounceService(shipZeroConfServiceType, "dummytest", 4289, []string{"txtvers=1", "more=more"})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		mux.Lock()
		defer mux.Unlock()

		entry, found := searchElement(addedEntries, "dummytest")
		return found && entry.service == shipZeroConfServiceType && entry.elements["more"] == "more" && entry.port == 4289
	}, 5*time.Second, 20*time.Millisecond)

	require.NoError(t, sut.UnannounceService(instanceID))

	require.Eventually(t, func() bool {
		mux.Lock()
		defer mux.Unlock()

		entry, found := searchElement(removedEntries, "dummytest")
		return found && entry.service == shipZeroConfServiceType && entry.elements["more"] == "more" && entry.port == 4289
	}, 2*time.Second, 20*time.Millisecond)

	instanceID, err = sut.AnnounceService(shipPairingZeroConfServiceType, "test", 4289, []string{"txtvers=1", "test=test"})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		mux.Lock()
		defer mux.Unlock()

		entry, found := searchElement(addedEntries, "test")
		return found && entry.service == shipPairingZeroConfServiceType && entry.elements["test"] == "test" && entry.port == 4289
	}, 5*time.Second, 20*time.Millisecond)

	require.NoError(t, sut.UnannounceService(instanceID))

	require.Eventually(t, func() bool {
		mux.Lock()
		defer mux.Unlock()

		entry, found := searchElement(removedEntries, "test")
		return found && entry.service == shipPairingZeroConfServiceType && entry.elements["test"] == "test" && entry.port == 4289
	}, 2*time.Second, 20*time.Millisecond)

	_, err = sut.AnnounceService(shipPairingZeroConfServiceType, "", 4289, []string{"txtvers=1", "test=test"})
	require.Error(t, err)
}

// pairingBrowseFactory feeds fixed entries to the pairing browser
type pairingBrowseFactory struct {
	DefaultZeroconfFactory
	entries []*zeroconf.ServiceEntry
}

func (f *pairingBrowseFactory) Browse(ctx context.Context, service, domain string, entries, removed chan<- *zeroconf.ServiceEntry, opts ...zeroconf.ClientOption) error {
	if service == shipPairingZeroConfServiceType {
		for _, e := range f.entries {
			entries <- e
		}
	}
	<-ctx.Done()
	return nil
}

func TestZeroconf_PairingTxtversOrder(t *testing.T) {
	entry := func(name string, txt ...string) *zeroconf.ServiceEntry {
		return &zeroconf.ServiceEntry{ServiceRecord: zeroconf.ServiceRecord{Instance: name}, Text: txt}
	}

	sut := NewZeroconfProvider(nil)
	sut.serverFactory = &pairingBrowseFactory{entries: []*zeroconf.ServiceEntry{
		entry("reordered", "parType=fpSha256", "txtvers=1"),
		entry("valid", "txtvers=1", "parType=fpSha256"),
	}}

	names := make(chan string, 2)
	sut.Start(api.PairingModeListener, false, func(elements map[string]string, name, host, serviceType string, addresses []net.IP, port int, remove bool) {
		names <- name
	})
	defer sut.Shutdown()

	assert.Equal(t, "valid", <-names)
	select {
	case name := <-names:
		t.Fatalf("unexpected entry %s", name)
	case <-time.After(100 * time.Millisecond):
	}
}
