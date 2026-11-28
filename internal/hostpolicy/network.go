package hostpolicy

import "net"

func networkOnline() (bool, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return false, err
	}
	for _, iface := range interfaces {
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		if routable(iface.Flags, addresses) {
			return true, nil
		}
	}
	return false, nil
}

// routable reports an operational interface with an address that can reach
// beyond the host. Many idle virtual interfaces are up without any address.
func routable(flags net.Flags, addresses []net.Addr) bool {
	if flags&net.FlagUp == 0 || flags&net.FlagRunning == 0 || flags&net.FlagLoopback != 0 {
		return false
	}
	for _, address := range addresses {
		if network, ok := address.(*net.IPNet); ok && network.IP.IsGlobalUnicast() {
			return true
		}
	}
	return false
}
