package server

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
)

// site is how visitors name the server.
type site struct {
	origin string // Scheme, name and port, as browsers write it.
	// isLocal means that only this computer can reach it, not even through a proxy that the owner named.
	isLocal    bool
	isSecure   bool // Browsers use HTTPS.
	hosts      map[string]bool
	cookieName string
}

// place is a site before the port is known.
type place struct {
	listen *net.TCPAddr
	public *url.URL // Nil if none was given.
}

// readSite refuses to serve other computers without HTTPS.
func readSite(listen, publicURL string) (place, error) {
	address, err := net.ResolveTCPAddr("tcp", listen)
	if err != nil {
		return place{}, fmt.Errorf("%w: %q is not an address to listen on, such as %s: %w", exchange.ErrBadOptions, listen, UsualAddress, err)
	}
	isForThisComputer := address.IP != nil && address.IP.IsLoopback()
	if publicURL == "" {
		if !isForThisComputer {
			return place{}, fmt.Errorf("%w: other computers can reach %s, so their browsers need HTTPS. Put a reverse proxy in front of it and give its address, such as --public-url https://notes.example.org",
				exchange.ErrBadOptions, listen)
		}
		return place{listen: address}, nil
	}
	public, err := url.Parse(publicURL)
	if err != nil {
		return place{}, fmt.Errorf("%w: --public-url: %w", exchange.ErrBadOptions, err)
	}
	isWhole := public.Hostname() != "" && public.User == nil && strings.Trim(public.Path, "/") == "" && public.RawQuery == "" && !public.ForceQuery && public.Fragment == ""
	if !isWhole || public.Scheme != "https" && public.Scheme != "http" {
		return place{}, fmt.Errorf("%w: --public-url must be a scheme and a name without a path, such as https://notes.example.org", exchange.ErrBadOptions)
	}
	if public.Port() != "" && !access.IsPort(public.Port()) {
		return place{}, fmt.Errorf("%w: the port in --public-url must be a number from 1 to 65535", exchange.ErrBadOptions)
	}
	if public.Scheme == "http" && !(isForThisComputer && access.IsLoopbackName(public.Hostname())) {
		return place{}, fmt.Errorf("%w: --public-url must start with https://, except for a server that only this computer can reach", exchange.ErrBadOptions)
	}
	return place{address, public}, nil
}

// at completes the site with the port on which the server listens.
func (p place) at(port int) site {
	local := net.JoinHostPort(p.listen.IP.String(), strconv.Itoa(port))
	if !p.listen.IP.IsLoopback() {
		local = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	}
	result := site{origin: "http://" + local, isLocal: true, hosts: map[string]bool{local: true},
		// Browsers send cookies to every port of a computer, so two servers need two names.
		cookieName: "knoten-" + strconv.Itoa(port)}
	for _, name := range []string{"localhost", "127.0.0.1", "::1"} {
		result.hosts[net.JoinHostPort(name, strconv.Itoa(port))] = true
	}
	if p.public == nil {
		return result
	}
	host := strings.ToLower(p.public.Host)
	usualPort := map[string]string{"https": ":443", "http": ":80"}[p.public.Scheme]
	host = strings.TrimSuffix(strings.TrimSuffix(host, usualPort), ":")
	result.origin = p.public.Scheme + "://" + host
	result.hosts[host], result.hosts[host+usualPort] = true, true
	if p.public.Scheme == "https" {
		result.isLocal, result.isSecure = false, true
		result.cookieName = "__Host-knoten" // Browsers then refuse it from another name and without HTTPS.
	}
	return result
}

func (s site) isKnownHost(host string) bool {
	host = strings.ToLower(host)
	return s.hosts[host] || s.hosts[host+":80"] // Browsers leave the usual port out.
}

func readProxy(text string) (netip.Prefix, error) {
	if text == "" {
		return netip.Prefix{}, nil
	}
	if strings.Contains(text, "%") {
		return netip.Prefix{}, fmt.Errorf("%w: --trusted-proxy cannot be limited to one network, as the %% in %q asks. Without that part, the address is trusted on every network",
			exchange.ErrBadOptions, text)
	}
	if address, err := netip.ParseAddr(text); err == nil {
		address = address.Unmap()
		return netip.PrefixFrom(address, address.BitLen()), nil
	}
	if addresses, err := netip.ParsePrefix(text); err == nil {
		return addresses.Masked(), nil
	}
	return netip.Prefix{}, fmt.Errorf("%w: --trusted-proxy must be an address such as 127.0.0.1, or a range such as 10.0.0.0/8, not %q", exchange.ErrBadOptions, text)
}
