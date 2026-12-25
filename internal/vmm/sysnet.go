package vmm

import (
	"net"
)

// netInterfaces is a small indirection so tests can keep host interfaces out
// of the way if needed.
var netInterfaces = net.Interfaces

func addrIP(addr net.Addr) net.IP {
	switch a := addr.(type) {
	case *net.IPNet:
		return a.IP
	case *net.IPAddr:
		return a.IP
	}
	return nil
}
