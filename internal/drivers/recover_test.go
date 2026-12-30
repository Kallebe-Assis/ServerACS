package drivers

import (
	"strings"
	"testing"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

func TestPlanRecovery(t *testing.T) {
	const w = "InternetGatewayDevice.WANDevice.1.WANConnectionDevice.1."
	ip098 := w + "WANIPConnection.1.Enable=1;" + w + "WANIPConnection.1.AddressingType=DHCP;" + w + "WANIPConnection.1.ConnectionType=IP_Routed;"
	ip181 := "Device.IP.Interface.1.LowerLayers=Device.Ethernet.Link.9;Device.IP.Interface.2.LowerLayers=Device.Ethernet.Link.1;Device.IP.Interface.2.Enable=1;Device.DHCPv4.Client.1.Enable=true;Device.DHCPv4.Client.1.Interface=Device.IP.Interface.2;Device.DHCPv4.Client.2.Enable=0;Device.DHCPv4.Client.2.Interface=Device.IP.Interface.1;"
	for _, c := range []struct {
		name, have string
		vlan       int
		add, want  string // want: gravações, "!" = erro que contém
	}{
		{"181 sem PPP", ip181, 0, "Device.PPP.Interface.", "Device.PPP.Interface.#.Username=u;Device.PPP.Interface.#.Password=s;Device.PPP.Interface.#.LowerLayers=Device.Ethernet.Link.1;Device.PPP.Interface.#.Enable=1;Device.IP.Interface.2.LowerLayers=Device.PPP.Interface.#;Device.DHCPv4.Client.1.Enable=0"},
		{"181 PPP pronto e desligado", ip181 + "Device.PPP.Interface.3.Username=;Device.PPP.Interface.3.Enable=0;Device.IP.Interface.4.LowerLayers=Device.PPP.Interface.3;Device.IP.Interface.4.Enable=0;", 0, "",
			"Device.PPP.Interface.3.Username=u;Device.PPP.Interface.3.Password=s;Device.PPP.Interface.3.Enable=1;Device.IP.Interface.4.Enable=1;Device.DHCPv4.Client.1.Enable=0"},
		{"181 com VLAN", ip181 + "Device.Ethernet.Link.1.LowerLayers=Device.Ethernet.VLANTermination.1;Device.Ethernet.VLANTermination.1.VLANID=1;", 30, "Device.PPP.Interface.", "Device.Ethernet.VLANTermination.1.VLANID=30"},
		{"181 sem onde pôr a VLAN", ip181, 30, "", "!VLAN"},
		{"181 dois DHCP", ip181 + "Device.DHCPv4.Client.3.Enable=1;Device.DHCPv4.Client.3.Interface=Device.IP.Interface.1;", 0, "", "!mais de uma"},
		{"181 vazio", "Device.Ethernet.Link.1.Enable=1;", 0, "", "!não achei"},
		{"098 sem PPP", ip098 + "InternetGatewayDevice.Layer3Forwarding.DefaultConnectionService=" + w + "WANIPConnection.1;", 0, w + "WANPPPConnection.",
			w + "WANPPPConnection.#.Username=u;" + w + "WANPPPConnection.#.Password=s;" + w + "WANPPPConnection.#.Enable=1;" + w + "WANPPPConnection.#.ConnectionType=IP_Routed;" + w + "WANPPPConnection.#.NATEnabled=1;" + w + "WANIPConnection.1.Enable=0;InternetGatewayDevice.Layer3Forwarding.DefaultConnectionService=" + w + "WANPPPConnection.#"},
		{"098 PPP pronto", ip098 + w + "WANPPPConnection.1.Username=;" + w + "WANPPPConnection.1.Enable=0;", 0, "", w + "WANPPPConnection.1.Username=u;" + w + "WANPPPConnection.1.Password=s;" + w + "WANPPPConnection.1.Enable=1;" + w + "WANIPConnection.1.Enable=0"},
		{"098 não mexe na gerência", ip098 + w + "WANIPConnection.2.Enable=1;" + w + "WANIPConnection.2.AddressingType=DHCP;" + w + "WANIPConnection.2.X_ZTE-COM_ServiceList=TR069;", 0, w + "WANPPPConnection.", w + "WANIPConnection.1.Enable=0"},
		{"098 duas iguais", ip098 + strings.ReplaceAll(ip098, "WANIPConnection.1", "WANIPConnection.2"), 0, "", "!mais de uma"},
		{"098 só bridge", w + "WANIPConnection.1.Enable=1;" + w + "WANIPConnection.1.ConnectionType=IP_Bridged;", 0, "", "!não achei"},
	} {
		var ps []cwmp.ParameterValue
		for _, l := range strings.Split(c.have, ";") {
			if n, v, ok := strings.Cut(l, "="); ok {
				ps = append(ps, cwmp.ParameterValue{Name: n, Value: v})
			}
		}
		p, err := PlanRecovery(ps, PPPoEChange{Username: "u", Password: "s", VLAN: c.vlan})
		if e, bad := strings.CutPrefix(c.want, "!"); bad {
			if err == nil || !strings.Contains(err.Error(), e) {
				t.Errorf("%s: erro %v, esperava %q", c.name, err, e)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := ""
		for _, v := range Fill(p.Values, "#") {
			got += v.Name + "=" + v.Value + ";"
		}
		if p.Add != c.add || !strings.Contains(got, c.want) {
			t.Errorf("%s: cria %q grava\n%s\nesperava %q\n%s", c.name, p.Add, got, c.add, c.want)
		}
		if strings.Contains(got, "WANIPConnection.2.") {
			t.Errorf("%s: mexeu na gerência", c.name)
		}
	}
}
