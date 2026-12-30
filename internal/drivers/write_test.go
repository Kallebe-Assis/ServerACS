package drivers

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

func pvs(s string) (out []cwmp.ParameterValue) {
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		n, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		v, t, _ := strings.Cut(v, "|")
		out = append(out, cwmp.ParameterValue{Name: n, Value: v, Type: t})
	}
	return
}

func show(vs []cwmp.ParameterValue) string {
	var o []string
	for _, v := range vs {
		o = append(o, fmt.Sprintf("%s=%s|%s", v.Name, v.Value, v.Type))
	}
	sort.Strings(o)
	return strings.Join(o, "\n")
}

func generic(t *testing.T, slug string) *Driver {
	r, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	return r.Get(slug)
}

func p[T any](v T) *T { return &v }

// índices trocados de propósito: a rede 1 usa o SSID 3 e o rádio 2
const wifi181 = `Device.WiFi.AccessPoint.1.Enable=1|boolean
Device.WiFi.AccessPoint.1.SSIDReference=Device.WiFi.SSID.3.
Device.WiFi.AccessPoint.1.Security.ModeEnabled=WPA2-Personal|string
Device.WiFi.AccessPoint.1.Security.KeyPassphrase=|string
Device.WiFi.AccessPoint.2.Enable=0|boolean
Device.WiFi.AccessPoint.2.SSIDReference=Device.WiFi.SSID.4
Device.WiFi.AccessPoint.2.Security.ModeEnabled=None|string
Device.WiFi.SSID.3.SSID=ORIGEM|string
Device.WiFi.SSID.3.Enable=1|boolean
Device.WiFi.SSID.3.LowerLayers=Device.WiFi.Radio.2.
Device.WiFi.SSID.4.SSID=Visita|string
Device.WiFi.SSID.4.LowerLayers=Device.WiFi.Radio.2.
Device.WiFi.Radio.2.Channel=9|unsignedInt
Device.WiFi.Radio.2.AutoChannelEnable=1|boolean
Device.WiFi.Radio.2.OperatingFrequencyBand=2.4GHz|string`

const wifi098 = `InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.SSID=Casa|string
InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.Enable=1|boolean
InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.Channel=6|unsignedInt
InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.BeaconType=None|string
InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.PreSharedKey.1.KeyPassphrase=|string`

func TestWiFiWrite(t *testing.T) {
	for _, c := range []struct {
		name, slug, have string
		in               WiFiChange
		same             bool
		want, err        string
	}{
		{"tr181 segue as referências e só grava o que muda", "generic-tr181", wifi181, WiFiChange{Index: "1", SSID: p("Nova"), Password: p("senha-nova"), Channel: p(6), Enabled: p(true)}, false,
			"Device.WiFi.AccessPoint.1.Security.KeyPassphrase=senha-nova|string\nDevice.WiFi.Radio.2.AutoChannelEnable=false|boolean\nDevice.WiFi.Radio.2.Channel=6|unsignedInt\nDevice.WiFi.SSID.3.SSID=Nova|string", ""},
		{"rede aberta ganha WPA2 com a senha", "generic-tr181", wifi181, WiFiChange{Index: "2", Password: p("senha-nova"), Enabled: p(true)}, false,
			"Device.WiFi.AccessPoint.2.Enable=true|boolean\nDevice.WiFi.AccessPoint.2.Security.KeyPassphrase=senha-nova|string\nDevice.WiFi.AccessPoint.2.Security.ModeEnabled=WPA2-Personal|string", ""},
		{"igual não grava nada", "generic-tr181", wifi181, WiFiChange{Index: "1", SSID: p("ORIGEM"), Channel: p(0)}, false, "", ""},
		{"automática repetida não regrava a senha", "generic-tr181", wifi181, WiFiChange{Band: "2.4", SSID: p("ORIGEM"), Password: p("senha-nova")}, true, "", ""},
		{"automática ignora banda que a CPE não tem", "generic-tr181", wifi181, WiFiChange{Band: "5", SSID: p("X")}, true, "", ""},
		{"rede que sumiu", "generic-tr181", wifi181, WiFiChange{Index: "9", SSID: p("X")}, false, "", "não existe mais"},
		{"tr098", "generic-tr098", wifi098, WiFiChange{Index: "1", SSID: p("Nova"), Password: p("senha-nova"), Enabled: p(false)}, false,
			"InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.BeaconType=11i|string\nInternetGatewayDevice.LANDevice.1.WLANConfiguration.1.Enable=false|boolean\nInternetGatewayDevice.LANDevice.1.WLANConfiguration.1.PreSharedKey.1.KeyPassphrase=senha-nova|string\nInternetGatewayDevice.LANDevice.1.WLANConfiguration.1.SSID=Nova|string", ""},
		{"sem canal automático", "generic-tr098", wifi098, WiFiChange{Index: "1", Channel: p(0)}, false, "", "canal automático"},
	} {
		got, err := generic(t, c.slug).WiFiWrite(pvs(c.have), []WiFiChange{c.in}, c.same)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: erro %v", c.name, err)
			}
			continue
		}
		if err != nil || show(got) != c.want {
			t.Errorf("%s: %v\n%s\nesperava\n%s", c.name, err, show(got), c.want)
		}
	}
}

const ppp181 = `Device.PPP.Interface.1.Username=|string
Device.PPP.Interface.1.Status=Down
Device.PPP.Interface.2.Username=paulo|string
Device.PPP.Interface.2.ConnectionStatus=Connected
Device.PPP.Interface.2.LastChange=500
Device.PPP.Interface.2.LowerLayers=Device.Ethernet.Link.4.
Device.Ethernet.Link.4.LowerLayers=Device.Ethernet.VLANTermination.7
Device.Ethernet.VLANTermination.7.VLANID=10|unsignedInt`

const wan = "InternetGatewayDevice.WANDevice.1.WANConnectionDevice."
const ppp098 = wan + `1.WANPPPConnection.1.Username=tr069@x|string
` + wan + `1.WANPPPConnection.1.ConnectionStatus=Connected
` + wan + `1.WANPPPConnection.1.X_HW_SERVICELIST=TR069
` + wan + `1.WANPPPConnection.1.X_HW_ServiceList=TR069
` + wan + `2.WANPPPConnection.1.Username=maria|string
` + wan + `2.WANPPPConnection.1.ConnectionStatus=Connected
` + wan + `2.WANPPPConnection.1.X_HW_ServiceList=INTERNET
` + wan + `2.WANPPPConnection.1.X_HW_VLAN=100|unsignedInt`

func TestPPPoEWrite(t *testing.T) {
	two := wan + "1.WANPPPConnection.1.Username=a\n" + wan + "2.WANPPPConnection.1.Username=b"
	for _, c := range []struct {
		name, have string
		in         PPPoEChange
		want, err  string
	}{
		{"tr181 acha a VLAN pelas camadas", ppp181, PPPoEChange{"novo", "s3nha", 20}, "Device.Ethernet.VLANTermination.7.VLANID=20|unsignedInt\nDevice.PPP.Interface.2.Password=s3nha|string\nDevice.PPP.Interface.2.Username=novo|string", ""},
		{"tr098 não toca na conexão de gerência", ppp098, PPPoEChange{"novo", "s3nha", 200}, wan + "2.WANPPPConnection.1.Password=s3nha|string\n" + wan + "2.WANPPPConnection.1.Username=novo|string\n" + wan + "2.WANPPPConnection.1.X_HW_VLAN=200|unsignedInt", ""},
		{"duas conexões iguais: recusa", two, PPPoEChange{"novo", "s", 0}, "", "mais de uma"},
		{"sem PPPoE", "Device.DeviceInfo.UpTime=1", PPPoEChange{"novo", "s", 0}, "", "não tem uma conexão"},
		{"VLAN que a CPE não mostra: nada é gravado", two[:strings.Index(two, "\n")], PPPoEChange{"novo", "s", 5}, "", "não mostra a VLAN"},
	} {
		got, err := PPPoEWrite(pvs(c.have), c.in, false)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) || got != nil {
				t.Errorf("%s: %v %v", c.name, err, got)
			}
			continue
		}
		if err != nil || show(got) != c.want {
			t.Errorf("%s: %v\n%s", c.name, err, show(got))
		}
	}
	if u, up, secs, err := PPPoEState(pvs(ppp181)); u != "paulo" || !up || secs != 500 || err != nil {
		t.Errorf("estado: %s %v %d %v", u, up, secs, err)
	}
}

func TestChecks(t *testing.T) {
	bad := []error{WiFiChange{}.Check(), WiFiChange{SSID: p("")}.Check(), WiFiChange{SSID: p(strings.Repeat("ã", 17))}.Check(), WiFiChange{Password: p("1234567")}.Check(),
		WiFiChange{Password: p("senhá-forte")}.Check(), WiFiChange{Band: "2.4", Channel: p(36)}.Check(), WiFiChange{Band: "5", Channel: p(38)}.Check(),
		PPPoEChange{Username: "a b"}.Check(), PPPoEChange{Username: "a", VLAN: 4095}.Check()}
	for i, e := range bad {
		if e == nil {
			t.Errorf("caso %d deveria ser recusado", i)
		}
	}
	for _, e := range []error{WiFiChange{SSID: p("Família José"), Password: p("12345678"), Band: "5", Channel: p(149)}.Check(), PPPoEChange{Username: "joao@isp", VLAN: 1}.Check()} {
		if e != nil {
			t.Error(e)
		}
	}
}
