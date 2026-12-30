package composition

import (
	"cmp"
	"fmt"
	"net/netip"
	"net/url"

	"github.com/cplieger/go/core/envx"
	"github.com/cplieger/go/core/urlform"
	"github.com/cplieger/go/health/v2/probe"
)

const (
	listenAddrVar     = "LISTEN_ADDR"
	defaultListenAddr = ":9847"
)

// listenAddrFromEnv returns the server's net.Listen address from LISTEN_ADDR, :9847 when unset,
// and the host:port a process in the container reaches it at. An address the health probe could
// not reach, or reaches on a host other than loopback, is an error naming the variable but not
// its value.
func listenAddrFromEnv() (addr, local string, err error) {
	addr = cmp.Or(envx.String(envx.K(listenAddrVar)), defaultListenAddr)
	u, err := probe.LocalURL(addr, "/")
	if err != nil {
		return addr, "", fmt.Errorf("%s: %w", listenAddrVar, err)
	}
	parsed, _ := url.Parse(u) // LocalURL returns only a URL url.Parse accepts
	if !loopbackHost(parsed.Hostname()) {
		return addr, "", fmt.Errorf("%s: the host is not empty, 0.0.0.0, ::, localhost or a loopback address without a zone "+
			"other than 127.255.255.255, which the healthcheck and the in-container API need", listenAddrVar)
	}
	return addr, parsed.Host, nil
}

// loopbackHost reports whether ALLOWED_HOSTS and the loopback-only routes admit a request
// addressed to host from inside the container. A zone is refused: httpserver's Host
// canonicalisation reads no zoned address as loopback. 127.255.255.255 is refused because it
// binds but cannot be dialled.
func loopbackHost(host string) bool {
	if urlform.EqualASCIIFold(host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.Zone() == "" && a.IsLoopback() &&
		a.Unmap() != netip.AddrFrom4([4]byte{127, 255, 255, 255})
}
