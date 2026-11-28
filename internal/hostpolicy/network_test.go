package hostpolicy

import (
	"net"
	"testing"
)

func TestRoutableRequiresOperationalInterfaceWithGlobalAddress(t *testing.T) {
	address := func(cidr string) net.Addr {
		ip, network, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		network.IP = ip
		return network
	}
	operational := net.FlagUp | net.FlagRunning
	for _, test := range []struct {
		name      string
		flags     net.Flags
		addresses []net.Addr
		want      bool
	}{
		{"private IPv4", operational, []net.Addr{address("192.168.1.20/24")}, true},
		{"global IPv6", operational, []net.Addr{address("2001:db8::1/64")}, true},
		{"no address", operational, nil, false},
		{"link-local only", operational, []net.Addr{address("fe80::1/64"), address("169.254.1.1/16")}, false},
		{"up without carrier", net.FlagUp, []net.Addr{address("172.17.0.1/16")}, false},
		{"loopback", operational | net.FlagLoopback, []net.Addr{address("127.0.0.1/8")}, false},
	} {
		if got := routable(test.flags, test.addresses); got != test.want {
			t.Errorf("%s: routable = %t, want %t", test.name, got, test.want)
		}
	}
}
