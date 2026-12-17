package drivers

import (
	"testing"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

func TestAutoDBM(t *testing.T) {
	cases := map[string]float64{"-21.5": -21.5, "-215": -21.5, "-21500": -21.5, "2.1": 2.1, "100": -20, "50": -23.01}
	for in, want := range cases {
		v, ok := tAutoDBM(in)
		if !ok || v.(float64) != want {
			t.Errorf("auto_dbm(%s) = %v %v, queria %v", in, v, ok, want)
		}
	}
	if _, ok := tAutoDBM("0"); ok {
		t.Error("0 é sem leitura")
	}
}

func TestGenericTR098(t *testing.T) {
	reg, err := NewRegistry()
	if err != nil {
		t.Fatal(err)
	}
	id := cwmp.DeviceID{Manufacturer: "Qualquer", OUI: "AABBCC", ProductClass: "X1", SerialNumber: "S1"}
	d := reg.Match(id, "", "tr098")
	if d == nil || d.Slug != "generic-tr098" {
		t.Fatalf("driver: %+v", d)
	}
	if d2 := reg.Match(id, "", "tr181"); d2.Slug != "generic-tr181" {
		t.Fatalf("tr181: %s", d2.Slug)
	}
	p := func(n, v string) cwmp.ParameterValue { return cwmp.ParameterValue{Name: n, Value: v} }
	res := d.Extract([]cwmp.ParameterValue{
		p("InternetGatewayDevice.DeviceInfo.UpTime", "3600"),
		p("InternetGatewayDevice.WANDevice.1.X_ZTE-COM_WANPONInterfaceConfig.RXPower", "-19.8"),
		p("InternetGatewayDevice.WANDevice.1.X_ZTE-COM_WANPONInterfaceConfig.TXPower", "2.3"),
		p("InternetGatewayDevice.WANDevice.1.WANConnectionDevice.1.WANPPPConnection.1.Username", ""),
		p("InternetGatewayDevice.WANDevice.1.WANConnectionDevice.2.WANPPPConnection.1.Username", "Cliente.Silva@isp"),
		p("InternetGatewayDevice.WANDevice.1.WANConnectionDevice.2.WANPPPConnection.1.ConnectionStatus", "Connected"),
		p("InternetGatewayDevice.WANDevice.1.WANConnectionDevice.2.WANPPPConnection.1.ExternalIPAddress", "100.64.3.4"),
		p("InternetGatewayDevice.ManagementServer.PeriodicInformInterval", "86400"),
		p("InternetGatewayDevice.LANDevice.1.Hosts.Host.1.MACAddress", "AA-BB-CC-00-11-22"),
		p("InternetGatewayDevice.LANDevice.1.Hosts.Host.1.HostName", "celular"),
		p("InternetGatewayDevice.LANDevice.1.Hosts.Host.1.Active", "1"),
		p("InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.SSID", "Casa"),
		p("InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.Channel", "6"),
		p("InternetGatewayDevice.LANDevice.1.WLANConfiguration.1.TotalAssociations", "3"),
		p("InternetGatewayDevice.LANDevice.1.WLANConfiguration.5.SSID", "Casa_5G"),
		p("InternetGatewayDevice.LANDevice.1.WLANConfiguration.5.Channel", "149"),
		p("InternetGatewayDevice.LANDevice.1.WLANConfiguration.5.TotalAssociations", "2"),
	})
	if v, _ := res.Float("rx_power"); v != -19.8 {
		t.Errorf("rx %v", res.Values["rx_power"])
	}
	if res.Str("pppoe_username") != "Cliente.Silva@isp" || res.Str("pppoe_status") != "Connected" || res.Str("wan_ip") != "100.64.3.4" {
		t.Errorf("pppoe %v", res.Values)
	}
	if v, _ := res.Int("inform_interval"); v != 86400 {
		t.Errorf("intervalo %v", v)
	}
	if len(res.Hosts) != 1 || res.Hosts[0].MAC != "aa:bb:cc:00:11:22" || !res.Hosts[0].Active {
		t.Errorf("hosts %+v", res.Hosts)
	}
	if len(res.WiFi) != 2 || res.WiFi[0].Band != "2.4" || res.WiFi[1].Band != "5" || res.WiFi[1].Clients != 2 {
		t.Errorf("wifi %+v", res.WiFi)
	}
}

func TestGenericTR181WiFiAndOptical(t *testing.T) {
	reg, _ := NewRegistry()
	d := reg.Get("generic-tr181")
	p := func(n, v string) cwmp.ParameterValue { return cwmp.ParameterValue{Name: n, Value: v} }
	res := d.Extract([]cwmp.ParameterValue{
		p("Device.Optical.Interface.1.OpticalSignalLevel", "-22350"),
		p("Device.PPP.Interface.1.Username", "joao"),
		p("Device.IP.Interface.1.IPv4Address.1.IPAddress", "192.168.1.1"),
		p("Device.IP.Interface.2.IPv4Address.1.IPAddress", "177.10.1.2"),
		p("Device.WiFi.Radio.1.OperatingFrequencyBand", "2.4GHz"),
		p("Device.WiFi.Radio.2.OperatingFrequencyBand", "5GHz"),
		p("Device.WiFi.SSID.1.SSID", "A"), p("Device.WiFi.SSID.1.LowerLayers", "Device.WiFi.Radio.1."),
		p("Device.WiFi.SSID.2.SSID", "B"), p("Device.WiFi.SSID.2.LowerLayers", "Device.WiFi.Radio.2."),
		p("Device.WiFi.AccessPoint.1.SSIDReference", "Device.WiFi.SSID.2."), p("Device.WiFi.AccessPoint.1.AssociatedDeviceNumberOfEntries", "4"),
	})
	if v, _ := res.Float("rx_power"); v != -22.35 {
		t.Errorf("rx %v", res.Values["rx_power"])
	}
	if res.Str("wan_ip") != "177.10.1.2" {
		t.Errorf("wan_ip %v", res.Values["wan_ip"])
	}
	if len(res.WiFi) != 1 || res.WiFi[0].SSID != "B" || res.WiFi[0].Band != "5" || res.WiFi[0].Clients != 4 {
		t.Errorf("wifi %+v", res.WiFi)
	}
}
