package httpserver

import (
	"net/netip"
	"testing"

	"github.com/buadamlaz/sambly/internal/samba"
)

func TestCheckNetwork(t *testing.T) {
	ifs := []samba.NetInterface{{Name: "eth0", Addrs: []netip.Prefix{netip.MustParsePrefix("192.0.2.2/24")}}}
	str, yes := func(s string) *string { return &s }, true
	for _, c := range []struct {
		name    string
		req     globalConfigRequest
		current map[string]string
		want    string
	}{
		{"known interface", globalConfigRequest{Interfaces: str("eth0")}, nil, ""},
		{"unknown interface", globalConfigRequest{Interfaces: str("eth0 eth9")}, nil, "interface_unknown"},
		{"another device's address", globalConfigRequest{Interfaces: str("100.64.0.9/32")}, nil, "interface_not_own"},
		{"one already there that is down", globalConfigRequest{Interfaces: str("tun0 eth0")}, map[string]string{"interfaces": "tun0"}, ""},
		{"only that one left while bound", globalConfigRequest{Interfaces: str("tun0")}, map[string]string{"interfaces": "tun0 eth0", "bind interfaces only": "yes"}, "interfaces_unreachable"},
		{"binding to nothing reachable", globalConfigRequest{BindInterfacesOnly: &yes}, map[string]string{"interfaces": "tun0"}, "interfaces_unreachable"},
		{"binding without a list", globalConfigRequest{BindInterfacesOnly: &yes}, nil, ""},
		{"cleared", globalConfigRequest{Interfaces: str("")}, map[string]string{"interfaces": "eth0", "bind interfaces only": "yes"}, ""},
		{"bad network", globalConfigRequest{HostsAllow: str("192.168.1.0/24, 10.0.0.0/40")}, nil, "hosts_entry_invalid"},
		{"good networks", globalConfigRequest{HostsAllow: str("192.168.1.0/24 EXCEPT 192.168.1.9")}, nil, ""},
	} {
		if got, _ := c.req.checkNetwork(c.current, ifs); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestGlobalEnumValue(t *testing.T) {
	for _, c := range [][3]string{
		{"min_protocol", "SMB2_10", "SMB2"}, {"min_protocol", "smb3", "SMB3_11"}, {"min_protocol", "NT1", "NT1"},
		{"server_signing", "required", "mandatory"}, {"server_signing", "auto", "auto"}, {"server_signing", "", ""},
		{"smb_encrypt", "Mandatory", "required"}, {"smb_encrypt", "no", "off"},
	} {
		if got := globalEnumValue(c[0], c[1]); got != c[2] {
			t.Errorf("%s %q: %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

func TestNetbiosSwitch(t *testing.T) {
	on, off := true, false
	content := "[global]\n   workgroup = W\n   disable netbios = yes\n\n[a]\n   path = /srv/a\n"
	for _, c := range []struct {
		name string
		set  *bool
		want bool
	}{{"on", &on, true}, {"off", &off, false}, {"off again", &off, false}, {"back on", &on, true}} {
		d, code := (&globalConfigRequest{Netbios: c.set}).directives(samba.GlobalDirectives(content))
		if code != "" {
			t.Fatalf("%s: %s", c.name, code)
		}
		before := content
		content = samba.ApplySetGlobalDirectives(content, d)
		if got := samba.NetBIOSOn(content); got != c.want || globalConfigJSON(content)["netbios"] != c.want {
			t.Errorf("%s: %v\n%s", c.name, got, content)
		}
		if c.name == "on" && samba.StartupSettings(samba.Smbd, before)["disable netbios"] == samba.StartupSettings(samba.Smbd, content)["disable netbios"] {
			t.Error("smbd is not asked to restart")
		}
	}
}
