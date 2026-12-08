package composition

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/cplieger/go/envx/v3"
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
	addr = cmp.Or(envx.String(listenAddrVar), defaultListenAddr)
	u, err := probe.LocalURL(addr, "/")
	if err != nil {
		return addr, "", fmt.Errorf("%s: %s", listenAddrVar, unreachableReason(addr, err))
	}
	parsed, _ := url.Parse(u) // LocalURL returns only a URL url.Parse accepts
	if !loopbackHost(parsed.Hostname()) {
		return addr, "", fmt.Errorf("%s: the host is not empty, 0.0.0.0, ::, localhost or a loopback address without a zone "+
			"other than 127.255.255.255, which the healthcheck and the in-container API need", listenAddrVar)
	}
	return addr, parsed.Host, nil
}

// unreachableReason words LocalURL's refusal of addr without the address: every LocalURL error
// but *net.AddrError's Err quotes it, so the other two refusals LocalURL documents are told apart
// here.
func unreachableReason(addr string, err error) string {
	if ae, ok := errors.AsType[*net.AddrError](err); ok {
		return ae.Err
	}
	_, port, _ := net.SplitHostPort(addr)
	if n, convErr := strconv.Atoi(port); convErr != nil || len(port) > 5 || strings.Trim(port, "0123456789") != "" || n < 1 || n > 65535 {
		return "the port is not a number from 1 to 65535"
	}
	return "the host gives no valid URL"
}

// loopbackHost reports whether ALLOWED_HOSTS and the loopback-only routes admit a request
// addressed to host from inside the container. A zone is refused: httpserver's Host
// canonicalisation reads no zoned address as loopback. 127.255.255.255 is refused because it
// binds but cannot be dialled.
func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(host)
	return err == nil && a.Zone() == "" && a.IsLoopback() &&
		a.Unmap() != netip.AddrFrom4([4]byte{127, 255, 255, 255})
}
