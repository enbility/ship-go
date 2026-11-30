package mdns

import (
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/enbility/zeroconf/v3/mocks"
	"github.com/stretchr/testify/require"
)

func TestZeroconfJoinGroupRetainedMembership(t *testing.T) {
	iface := &net.Interface{Index: 1}
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251)}
	conn := mocks.NewMockPacketConn(t)
	conn.EXPECT().JoinGroup(iface, group).Return(os.NewSyscallError("setsockopt", syscall.EADDRINUSE)).Once()
	conn.EXPECT().JoinGroup(iface, group).Return(os.NewSyscallError("setsockopt", syscall.ENODEV)).Once()

	wrapped := zeroconfPacketConn{conn}
	require.NoError(t, wrapped.JoinGroup(iface, group))
	require.ErrorIs(t, wrapped.JoinGroup(iface, group), syscall.ENODEV)
}
