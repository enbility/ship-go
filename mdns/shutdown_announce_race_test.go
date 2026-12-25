package mdns

import (
	"sync"
	"testing"

	"github.com/enbility/ship-go/api"
	"github.com/enbility/ship-go/mocks"
	"github.com/stretchr/testify/mock"
)

// TestShutdownConcurrentAnnounceNoRace runs Shutdown and AnnounceMdnsEntry
// concurrently. Before the provider lock was added, Shutdown wrote
// m.mdnsProvider = nil while AnnounceMdnsEntry read it, which is a data race
// and could dereference nil in AnnounceMdnsEntry.
func TestShutdownConcurrentAnnounceNoRace(t *testing.T) {
	for i := 0; i < 200; i++ {
		provider := mocks.NewMdnsProviderInterface(t)
		provider.On("Start", mock.Anything, mock.Anything, mock.Anything).Maybe().Return(true)
		provider.On("Shutdown").Maybe().Return()
		provider.On("UnannounceService", mock.Anything).Maybe().Return(nil)
		provider.On("AnnounceService", mock.Anything, mock.Anything, mock.Anything, mock.Anything).Maybe().Return("id", nil)

		mgr := NewMDNS("test", "brand", "model", "EnergyManagementSystem", "12345",
			[]api.DeviceCategoryType{api.DeviceCategoryTypeEnergyManagementSystem},
			"shipid", "serviceName", 4729, nil, MdnsProviderSelectionTestSetup)
		mgr.SetMdnsProvider(provider)
		mgr.isStarted = true

		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); mgr.Shutdown() }()
		go func() { defer wg.Done(); _ = mgr.AnnounceMdnsEntry() }()
		wg.Wait()
	}
}
