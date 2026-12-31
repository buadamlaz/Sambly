package samba

import (
	"net"
	"net/netip"
	"path"
	"regexp"
	"strings"
)

// NetInterface is one of the server's network interfaces.
type NetInterface struct {
	Name  string
	Addrs []netip.Prefix
}

var (
	dockerIfaceRe = regexp.MustCompile(`^(docker\d+|docker_gwbridge|br-[0-9a-f]{12}|veth.*)$`)
	vpnIfaceRe    = regexp.MustCompile(`^(tailscale|wg|tun|tap|zt|ppp)`)
)

// Kind groups interfaces for the picker, by the names Docker and the usual
// VPNs give theirs: "loopback", "docker", "vpn" or "lan".
func (n NetInterface) Kind() string {
	switch {
	case len(n.Addrs) > 0 && n.Addrs[0].Addr().IsLoopback():
		return "loopback"
	case dockerIfaceRe.MatchString(n.Name):
		return "docker"
	case vpnIfaceRe.MatchString(n.Name):
		return "vpn"
	}
	return "lan"
}

// Network returns the first IPv4 network the interface is on.
func (n NetInterface) Network() string {
	for _, p := range n.Addrs {
		if p.Addr().Is4() {
			return p.Masked().String()
		}
	}
	return ""
}

// ListInterfaces returns the interfaces that are up and have an address,
// leaving link-local IPv6 out.
func ListInterfaces() ([]NetInterface, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []NetInterface
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := i.Addrs()
		if err != nil {
			continue
		}
		n := NetInterface{Name: i.Name}
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && !p.Addr().IsLinkLocalUnicast() {
				n.Addrs = append(n.Addrs, p)
			}
		}
		if len(n.Addrs) > 0 {
			out = append(out, n)
		}
	}
	return out, nil
}

// SplitHostList splits an "interfaces" or "hosts allow" value into entries.
func SplitHostList(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return strings.ContainsRune(" ,;\t", r) })
}

// parseNet reads "address/bits" or "address/netmask", keeping the address
// as written.
func parseNet(s string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p, true
	}
	addr, mask, _ := strings.Cut(s, "/")
	a, err := netip.ParseAddr(addr)
	m := net.ParseIP(mask).To4()
	if err != nil || m == nil || !a.Is4() {
		return netip.Prefix{}, false
	}
	bits, size := net.IPMask(m).Size()
	if size == 0 {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, bits), true
}

// Matches reports whether smbd would take entry (one part of "interfaces")
// to mean this interface: its name, with * and ? as wildcards, its address,
// or the network it is on ("192.168.1.0/24"). The address of another machine
// on that network matches nothing, with or without a mask.
func (n NetInterface) Matches(entry string) bool {
	if ok, err := path.Match(strings.ToLower(entry), strings.ToLower(n.Name)); err == nil && ok {
		return true
	}
	want, ok := parseNet(entry)
	if !ok {
		a, err := netip.ParseAddr(entry)
		if err != nil {
			return false
		}
		want = netip.PrefixFrom(a, a.BitLen())
	}
	for _, p := range n.Addrs {
		if p.Addr() == want.Addr() || want == want.Masked() && want.Contains(p.Addr()) {
			return true
		}
	}
	return false
}

// SelectedBy returns the names of the interfaces entry selects. A name can
// be a pattern for several; an address or network is only ever the first
// one in it, which is all smbd takes.
func SelectedBy(entry string, ifs []NetInterface) []string {
	var out []string
	for _, n := range ifs {
		if n.Matches(entry) {
			out = append(out, n.Name)
			if strings.ContainsAny(entry, ".:") {
				break
			}
		}
	}
	return out
}

// ValidHostEntry reports whether one part of "hosts allow" can mean
// something: a malformed address is not an error to Samba, it just never
// matches anyone.
func ValidHostEntry(e string) bool {
	if strings.Contains(e, "/") {
		_, ok := parseNet(e)
		return ok
	}
	if strings.Trim(e, "0123456789.") != "" {
		if strings.Contains(e, ":") {
			_, err := netip.ParseAddr(e)
			return err == nil
		}
		return true // a host name, ".domain", ALL, LOCAL, EXCEPT
	}
	// An address, or the start of one: "192.168.1."
	parts := strings.Split(strings.TrimSuffix(e, "."), ".")
	if len(parts) > 4 || len(parts) == 4 && strings.HasSuffix(e, ".") || len(parts) < 4 && !strings.HasSuffix(e, ".") {
		return false
	}
	for len(parts) < 4 {
		parts = append(parts, "0")
	}
	_, err := netip.ParseAddr(strings.Join(parts, "."))
	return err == nil
}
