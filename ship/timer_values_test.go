//go:build test
// +build test

package ship

import "time"

// Test timer values - much shorter to prevent long-running tests
func getHelloInitTimeout() time.Duration {
	return 500 * time.Millisecond // Production: 60s
}

func getHelloIncTimeout() time.Duration {
	return 500 * time.Millisecond // Production: 60s, the same value as T_hello_init
}

func getAbortDelay() time.Duration {
	return 100 * time.Millisecond // Production: 1s
}

func getCmiTimeout() time.Duration {
	return 500 * time.Millisecond // Production: 10s
}

func getAccessMethodsTimeout() time.Duration {
	return 500 * time.Millisecond // Production: 60s
}

// Override timer variables for tests
func init() {
	tAbortDelay = 100 * time.Millisecond
	tHelloProlongMin = 100 * time.Millisecond        // Production: 1s
	tHelloProlongThrInc = 200 * time.Millisecond     // Production: 30s
	tHelloProlongWaitingGap = 100 * time.Millisecond // Production: 15s
}
