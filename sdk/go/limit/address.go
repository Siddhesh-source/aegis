package limit

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// Address is where a request comes from. X-Forwarded-For counts only as far as
// proxies of ours have written it: from right to left, up to the first address
// that is not trusted. Whatever stands before that can be made up. The zero
// address means that the connection has none, as a Unix socket.
func Address(r *http.Request, trusted ...netip.Prefix) netip.Addr {
	ours := func(a netip.Addr) bool {
		return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	at := peer.Addr().Unmap().WithZone("")
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for _, hop := range slices.Backward(hops) {
		if !ours(at) {
			break
		}
		next, err := netip.ParseAddr(strings.TrimSpace(hop))
		if err != nil {
			break // our proxy wrote no address, so it is the last one that we know
		}
		at = next.Unmap().WithZone("")
	}
	return at
}
