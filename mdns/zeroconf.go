package mdns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/enbility/ship-go/api"
	"github.com/enbility/ship-go/logging"
	"github.com/enbility/zeroconf/v3"
	zeroconfapi "github.com/enbility/zeroconf/v3/api"
)

// ZeroconfServerInterface abstracts zeroconf.Server for testing
type ZeroconfServerInterface interface {
	Shutdown()
}

// ZeroconfFactoryInterface abstracts zeroconf.Register for testing
type ZeroconfFactoryInterface interface {
	Register(serviceName, serviceType, domain string, port int, txt []string, ifaces []net.Interface) (ZeroconfServerInterface, error)
	Browse(ctx context.Context, service, domain string, entries, removed chan<- *zeroconf.ServiceEntry, opts ...zeroconf.ClientOption) error
}

// DefaultZeroconfFactory implements ZeroconfFactoryInterface using real zeroconf
type DefaultZeroconfFactory struct{}

func (f *DefaultZeroconfFactory) Register(serviceName, serviceType, domain string, port int, txt []string, ifaces []net.Interface) (ZeroconfServerInterface, error) {
	connFactory := zeroconfConnectionFactory{zeroconf.NewConnectionFactory()}
	return zeroconf.Register(serviceName, serviceType, domain, port, txt, ifaces,
		zeroconf.TTL(120), zeroconf.WithServerConnFactory(connFactory))
}

func (f *DefaultZeroconfFactory) Browse(ctx context.Context, service, domain string, entries, removed chan<- *zeroconf.ServiceEntry, opts ...zeroconf.ClientOption) error {
	connFactory := zeroconfConnectionFactory{zeroconf.NewConnectionFactory()}
	opts = append([]zeroconf.ClientOption{zeroconf.WithClientConnFactory(connFactory)}, opts...)
	return zeroconf.Browse(ctx, service, domain, entries, removed, opts...)
}

type zeroconfConnectionFactory struct {
	zeroconfapi.ConnectionFactory
}

func (f zeroconfConnectionFactory) CreateIPv4Conn(ifaces []net.Interface) (zeroconfapi.PacketConn, error) {
	conn, err := f.ConnectionFactory.CreateIPv4Conn(ifaces)
	if err != nil {
		return nil, err
	}
	return zeroconfPacketConn{conn}, nil
}

func (f zeroconfConnectionFactory) CreateIPv6Conn(ifaces []net.Interface) (zeroconfapi.PacketConn, error) {
	conn, err := f.ConnectionFactory.CreateIPv6Conn(ifaces)
	if err != nil {
		return nil, err
	}
	return zeroconfPacketConn{conn}, nil
}

type zeroconfPacketConn struct {
	zeroconfapi.PacketConn
}

func (c zeroconfPacketConn) JoinGroup(iface *net.Interface, group net.Addr) error {
	err := c.PacketConn.JoinGroup(iface, group)
	// Linux can retain a socket's multicast membership when an interface
	// disappears from zeroconf's inventory. Treat the retained membership
	// as a successful join so zeroconf reactivates the interface.
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil
	}
	return err
}

type ZeroconfProvider struct {
	ifaces        []net.Interface
	ifacesChanged chan struct{} // restarts browsing on interface updates

	ctx    context.Context
	cancel context.CancelFunc

	// One server per service instance - fixes architectural flaw
	instanceServers map[string]ZeroconfServerInterface // instanceID -> dedicated server

	// Instance management for the new interface
	instanceCounter  int
	serviceInstances map[string]*zeroconfInstanceData // instanceID -> service data

	// Track if the provider is already started to prevent duplicate goroutines
	isStarted    bool
	listenerDone chan struct{} // closed when chanListener exits

	// Factory for creating ZeroconfServerInterface instances (injectable for testing)
	serverFactory ZeroconfFactoryInterface

	mux sync.Mutex
}

// zeroconfInstanceData holds service instance information for cleanup
type zeroconfInstanceData struct {
	ServiceType string
	ServiceName string
	Port        int
	Txt         []string
}

// NewZeroconfProvider creates a zeroconf provider. A nil ifaces uses all
// interfaces, an empty non-nil one none until UpdateInterfaces is called.
func NewZeroconfProvider(ifaces []net.Interface) *ZeroconfProvider {
	return &ZeroconfProvider{
		ifaces:           ifaces,
		ifacesChanged:    make(chan struct{}, 1),
		instanceServers:  make(map[string]ZeroconfServerInterface),
		instanceCounter:  0,
		serviceInstances: make(map[string]*zeroconfInstanceData),
		serverFactory:    &DefaultZeroconfFactory{},
	}
}

// UpdateInterfaces updates the interface list in a thread-safe manner.
// ZeroconfProvider uses ifaces; ifaceIndexes is ignored.
func (z *ZeroconfProvider) UpdateInterfaces(ifaces []net.Interface, _ []int32) {
	z.mux.Lock()
	z.ifaces = ifaces
	z.mux.Unlock()

	select {
	case z.ifacesChanged <- struct{}{}:
	default:
	}
}

// getIfaces returns a copy of the interface list in a thread-safe manner
func (z *ZeroconfProvider) getIfaces() []net.Interface {
	z.mux.Lock()
	defer z.mux.Unlock()
	// Return a copy to avoid race conditions; keeps nil distinct from empty
	return slices.Clone(z.ifaces)
}

// ZeroconfProvider implements the standard MdnsProviderInterface
// For multi-service support, wrap with MultiServiceAdapter
var _ api.MdnsProviderInterface = (*ZeroconfProvider)(nil)

func (z *ZeroconfProvider) Start(pairingMode api.PairingMode, autoReconnect bool, cb api.MdnsResolveCB) bool {
	z.mux.Lock()
	if z.isStarted {
		z.mux.Unlock()
		logging.Log().Debug("mdns: ZeroconfProvider already started, ignoring duplicate Start()")
		return true
	}
	z.isStarted = true
	z.listenerDone = make(chan struct{})
	// Create the context here, under the lock, so Shutdown() can always cancel
	// it even if the goroutine hasn't started running yet.
	z.ctx, z.cancel = context.WithCancel(context.Background())
	z.mux.Unlock()

	go z.chanListener(pairingMode, cb)

	logging.Log().Debug("mdns: using zeroconf")

	return true
}

func (z *ZeroconfProvider) Shutdown() {
	// Unannounce all service instances
	z.mux.Lock()
	instancesToRemove := make([]string, 0, len(z.serviceInstances))
	for instanceID := range z.serviceInstances {
		instancesToRemove = append(instancesToRemove, instanceID)
	}
	z.mux.Unlock()

	for _, instanceID := range instancesToRemove {
		_ = z.UnannounceService(instanceID)
	}

	z.mux.Lock()
	if z.cancel != nil {
		z.cancel()
		z.cancel = nil
	}

	// Reset the started flag so the provider can be restarted if needed
	z.isStarted = false
	done := z.listenerDone
	z.mux.Unlock()

	// Wait for the chanListener goroutine to finish before returning,
	// so a subsequent Start() won't race with the old goroutine.
	if done != nil {
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			logging.Log().Debug("mdns: zeroconf chanListener did not exit in time")
		}
	}
}

/* Enhanced Provider Interface Implementation - TDD Stubs */
// AnnounceService announces a specific service type and returns an instance ID
func (z *ZeroconfProvider) AnnounceService(serviceType, serviceName string, port int, txt []string) (string, error) {
	// Determine domain based on service type
	domain := "local."
	if serviceType == shipZeroConfServiceType {
		domain = shipZeroConfDomain
	}
	z.mux.Lock()
	// Generate unique instance ID first
	z.instanceCounter++
	instanceID := strconv.Itoa(z.instanceCounter)
	z.mux.Unlock()

	// Create dedicated server for this specific instance
	ifaces := z.getIfaces()
	server, err := z.serverFactory.Register(serviceName, serviceType, domain, port, txt, ifaces)
	if err != nil {
		return "", fmt.Errorf("failed to register %s service: %w", serviceType, err)
	}

	z.mux.Lock()
	defer z.mux.Unlock()

	// Store dedicated server for this instance - no sharing
	z.instanceServers[instanceID] = server

	// Store instance data for cleanup
	z.serviceInstances[instanceID] = &zeroconfInstanceData{
		ServiceType: serviceType,
		ServiceName: serviceName,
		Port:        port,
		Txt:         txt,
	}

	return instanceID, nil
}

// UnannounceService removes a service instance by its instance ID
func (z *ZeroconfProvider) UnannounceService(instanceID string) error {
	z.mux.Lock()
	defer z.mux.Unlock()

	// Look up instance data
	_, exists := z.serviceInstances[instanceID]
	if !exists {
		return api.ErrPairingNotActive
	}

	// Shutdown the dedicated server for this instance
	if server, serverExists := z.instanceServers[instanceID]; serverExists {
		server.Shutdown()
		delete(z.instanceServers, instanceID)
	}

	// Clean up instance data
	delete(z.serviceInstances, instanceID)

	return nil
}

// browse runs Browse until ctx is cancelled. Afterwards its channels are
// drained until Browse returns, so a pending send cannot block it.
func (z *ZeroconfProvider) browse(ctx context.Context, service string, ifaces []net.Interface) (chan *zeroconf.ServiceEntry, chan *zeroconf.ServiceEntry) {
	entries, removed := make(chan *zeroconf.ServiceEntry, 2), make(chan *zeroconf.ServiceEntry, 2)
	done := make(chan struct{})

	go func() {
		_ = z.serverFactory.Browse(ctx, service, shipZeroConfDomain, entries, removed, zeroconf.SelectIfaces(ifaces))
		close(done)
	}()

	go func() {
		<-ctx.Done()
		// zeroconf closes both channels when cancelled
		for e, r := entries, removed; ; {
			select {
			case _, ok := <-e:
				if !ok {
					e = nil
				}
			case _, ok := <-r:
				if !ok {
					r = nil
				}
			case <-done:
				return
			}
		}
	}()

	return entries, removed
}

func (z *ZeroconfProvider) chanListener(pairingMode api.PairingMode, cb api.MdnsResolveCB) {
	// Capture the done channel and context that belong to THIS goroutine's lifecycle.
	// Doing this at entry (not inside the defer) ensures that even if a concurrent
	// Shutdown()+Start() replaces z.listenerDone or z.ctx, we always signal the right
	// channel and listen to the right context — preventing a double-close panic.
	z.mux.Lock()
	myDone := z.listenerDone
	myCtx := z.ctx
	z.mux.Unlock()

	defer func() {
		close(myDone)
	}()

	var zcEntries, zcRemoved, zcPairingEntries, zcPairingRemoved chan *zeroconf.ServiceEntry

	// zeroconf browses a fixed interface list, so browsing is restarted on every interface update
	browseCancel := func() {}
	defer func() { browseCancel() }()

	browse := func() {
		browseCancel()
		zcEntries, zcRemoved, zcPairingEntries, zcPairingRemoved = nil, nil, nil, nil

		var browseCtx context.Context
		browseCtx, browseCancel = context.WithCancel(myCtx)

		// an empty list would make zeroconf browse all interfaces
		ifaces := z.getIfaces()
		if ifaces != nil && len(ifaces) == 0 {
			return
		}

		zcEntries, zcRemoved = z.browse(browseCtx, shipZeroConfServiceType, ifaces)
		if pairingMode == api.PairingModeListener || pairingMode == api.PairingModeBoth {
			zcPairingEntries, zcPairingRemoved = z.browse(browseCtx, shipPairingZeroConfServiceType, ifaces)
		}
	}
	browse()

	for {
		select {
		case <-myCtx.Done():
			return
		case <-z.ifacesChanged:
			browse()
		case service := <-zcRemoved:
			// Zeroconf has issues with merging mDNS data and sometimes reports incomplete records
			if service == nil || len(service.Text) == 0 {
				continue
			}

			elements, uniqueKeys := parseTxt(service.Text)

			if !uniqueKeys {
				logging.Log().Errorf("duplicate keys in txt record: %v", service.Text)
				continue
			}

			if !validateTxtversOrder(service.Text) {
				logging.Log().Errorf("invalid order - must lead with txtvers: %v", service.Text)
				continue
			}

			addresses := service.AddrIPv4
			cb(elements, service.Instance, service.HostName, service.Service, addresses, service.Port, true)

		case service := <-zcEntries:
			// Zeroconf has issues with merging mDNS data and sometimes reports incomplete records
			if service == nil || len(service.Text) == 0 {
				continue
			}

			elements, uniqueKeys := parseTxt(service.Text)

			if !uniqueKeys {
				logging.Log().Errorf("duplicate keys in txt record: %v", service.Text)
				continue
			}

			if !validateTxtversOrder(service.Text) {
				logging.Log().Errorf("invalid order - must lead with txtvers: %v", service.Text)
				continue
			}

			addresses := service.AddrIPv4
			addresses = append(addresses, service.AddrIPv6...)
			cb(elements, service.Instance, service.HostName, service.Service, addresses, service.Port, false)

		case service := <-zcPairingRemoved:
			// Handle removed pairing services
			if service == nil {
				continue
			}

			elements, uniqueKeys := parseTxt(service.Text)

			if !uniqueKeys {
				logging.Log().Errorf("duplicate keys in txt record: %v", service.Text)
			}

			addresses := service.AddrIPv4
			// Pass _shippairing._tcp as service type to ensure proper routing
			cb(elements, service.Instance, service.HostName, shipPairingZeroConfServiceType, addresses, service.Port, true)

		case service := <-zcPairingEntries:
			// Handle discovered pairing services
			if service == nil || len(service.Text) == 0 {
				continue
			}

			elements, uniqueKeys := parseTxt(service.Text)

			if !uniqueKeys {
				logging.Log().Errorf("duplicate keys in txt record: %v", service.Text)
				continue
			}

			addresses := service.AddrIPv4
			addresses = append(addresses, service.AddrIPv6...)
			// Pass _shippairing._tcp as service type to ensure proper routing
			cb(elements, service.Instance, service.HostName, shipPairingZeroConfServiceType, addresses, service.Port, false)
		}
	}
}
