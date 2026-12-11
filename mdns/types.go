package mdns

const shipZeroConfServiceType string = "_ship._tcp"
const shipZeroConfDomain string = "local."
const shipPairingZeroConfServiceType string = "_shippairing._tcp"

// SHIP Pairing Service 5.3: shippairing SRV records carry an unused port, nothing listens on it (discard)
const shipPairingZeroConfPort = 9

// ServiceType represents the type of mDNS service being processed
type ServiceType uint

const (
	ServiceTypeUnknown ServiceType = iota
	ServiceTypeShip
	ServiceTypeShipPairing
)
