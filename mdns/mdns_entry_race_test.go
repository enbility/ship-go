package mdns

import (
	"net"
	"strconv"
	"sync"
	"testing"

	"github.com/enbility/ship-go/api"
)

// An update of a known SHIP entry must not write the entry that
// copyMdnsEntries (and so RequestMdnsEntries / RegisterRemoteService)
// reads under m.mux. Run with -race: before the fix, processShipMdnsEntry
// mutated the shared *api.MdnsEntry returned by mdnsEntry() without the
// lock.
func TestShipEntryUpdateDoesNotRaceWithCopy(t *testing.T) {
	m := &MdnsManager{entries: map[string]*api.MdnsEntry{}}
	elements := func(i int) map[string]string {
		return map[string]string{
			"txtvers": "1", "id": "device-1", "path": "/ship/", "ski": "device1ski",
			"register": "false", "brand": "Brand" + strconv.Itoa(i), "model": "Model",
		}
	}
	addr := []net.IP{net.ParseIP("192.0.2.1")}
	m.processShipMdnsEntry(elements(0), "device-1-service", "device-1.local", addr, 4712, false)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i < 200; i++ {
			m.processShipMdnsEntry(elements(i), "device-1-service", "device-1.local",
				[]net.IP{net.ParseIP("192.0.2." + strconv.Itoa(i%250+1))}, 4712, false)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = m.copyMdnsEntries()
		}
	}()
	wg.Wait()

	got := m.copyMdnsEntries()["device-1-service"]
	if got == nil || got.Brand != "Brand199" {
		t.Fatalf("entry after the updates: %+v", got)
	}
}
