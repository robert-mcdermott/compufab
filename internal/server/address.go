package server

import (
	"net"
	"strconv"
)

// addressOf returns where other machines probably reach a server that listens
// at l, or "" if they cannot. People who open the portal as localhost would
// otherwise have to find that out.
func addressOf(l net.Addr) string {
	at, ok := l.(*net.TCPAddr)
	if !ok || at.IP.IsLoopback() {
		return ""
	}
	ip := at.IP
	if ip == nil || ip.IsUnspecified() {
		// This sends nothing. It only asks the system which of its addresses it
		// would use for one that is elsewhere.
		c, err := net.Dial("udp", "192.0.2.1:9")
		if err != nil {
			return ""
		}
		defer c.Close()
		ip = c.LocalAddr().(*net.UDPAddr).IP
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(at.Port))
}
