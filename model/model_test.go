package model

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// SHIP XSD: extension/binary is xs:hexBinary, which maps to a JSON string
func TestShipDataExtensionBinary(t *testing.T) {
	var data ShipData
	err := json.Unmarshal([]byte(`{"data":{"header":{"protocolId":"ee1.0"},"payload":{},"extension":{"extensionId":"x","binary":"0A0B"}}}`), &data)
	require.NoError(t, err)
	require.NotNil(t, data.Data.Extension)
	require.NotNil(t, data.Data.Extension.Binary)
	assert.Equal(t, "0A0B", *data.Data.Extension.Binary)
}
