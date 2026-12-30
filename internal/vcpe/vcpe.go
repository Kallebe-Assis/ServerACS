// Package vcpe é uma CPE TR-181 de mentira que guarda o que gravam nela, nos moldes da Mercusys MR30G: serve aos
// testes e ao modo live do qacs-sim, para ver o painel funcionando sem um aparelho.
package vcpe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

// CPE é o aparelho. Os campos exportados podem ser trocados entre uma sessão e outra.
type CPE struct {
	URL, User, Pass string
	Dev             cwmp.DeviceID
	ConnReqURL      string
	Refuse          string // nome (ou parte) de parâmetro que ela não deixa gravar
	Update          string // versão que passa a ter depois de baixar um firmware ("" = o download falha)

	mu      sync.Mutex
	order   []string
	vals    map[string]*cwmp.ParameterValue
	started time.Time
	client  *http.Client
	auth    string
	pending []string            // eventos do próximo Inform
	redial  bool                // o login PPPoE mudou: cai e volta
	done    string              // TransferComplete a mandar
	Log     []string            // métodos recebidos na última sessão
	OnRPC   func(method string) // chamado antes de responder a cada pedido do ACS
	Got     string              // SHA-256 do último firmware baixado
}

const factory = `DeviceInfo.SoftwareVersion=1.15.1 Build 250917|string
DeviceInfo.HardwareVersion=MR30G 1.20|string
DeviceInfo.UpTime=0|unsignedInt
ManagementServer.PeriodicInformInterval=86400|unsignedInt
ManagementServer.PeriodicInformEnable=1|boolean
ManagementServer.URL=|string
ManagementServer.Username=|string
ManagementServer.Password=|string
ManagementServer.ConnectionRequestURL=|string
ManagementServer.ConnectionRequestUsername=|string
ManagementServer.ConnectionRequestPassword=|string
PPP.Interface.1.Enable=1|boolean
PPP.Interface.1.Username=fabrica|string
PPP.Interface.1.Password=|string
PPP.Interface.1.ConnectionStatus=Connected|string
PPP.Interface.1.LowerLayers=Device.Ethernet.Link.1.|string
Ethernet.Link.1.LowerLayers=Device.Ethernet.VLANTermination.1.|string
Ethernet.VLANTermination.1.VLANID=10|unsignedInt
WiFi.Radio.1.OperatingFrequencyBand=2.4GHz|string
WiFi.Radio.1.Channel=9|unsignedInt
WiFi.Radio.1.AutoChannelEnable=1|boolean
WiFi.Radio.2.OperatingFrequencyBand=5GHz|string
WiFi.Radio.2.Channel=44|unsignedInt
WiFi.Radio.2.AutoChannelEnable=1|boolean
WiFi.SSID.1.SSID=MERCUSYS_58B3|string
WiFi.SSID.1.Enable=1|boolean
WiFi.SSID.1.LowerLayers=Device.WiFi.Radio.1.|string
WiFi.SSID.2.SSID=MEGuest_58B3|string
WiFi.SSID.2.Enable=0|boolean
WiFi.SSID.2.LowerLayers=Device.WiFi.Radio.1.|string
WiFi.SSID.3.SSID=MERCUSYS_58B3_5G|string
WiFi.SSID.3.Enable=1|boolean
WiFi.SSID.3.LowerLayers=Device.WiFi.Radio.2.|string
WiFi.AccessPoint.1.Enable=1|boolean
WiFi.AccessPoint.1.SSIDReference=Device.WiFi.SSID.1.|string
WiFi.AccessPoint.1.AssociatedDeviceNumberOfEntries=1|unsignedInt
WiFi.AccessPoint.1.Security.ModeEnabled=WPA2-Personal|string
WiFi.AccessPoint.1.Security.KeyPassphrase=|string
WiFi.AccessPoint.2.Enable=0|boolean
WiFi.AccessPoint.2.SSIDReference=Device.WiFi.SSID.2.|string
WiFi.AccessPoint.2.Security.ModeEnabled=None|string
WiFi.AccessPoint.2.Security.KeyPassphrase=|string
WiFi.AccessPoint.3.Enable=1|boolean
WiFi.AccessPoint.3.SSIDReference=Device.WiFi.SSID.3.|string
WiFi.AccessPoint.3.Security.ModeEnabled=WPA2-Personal|string
WiFi.AccessPoint.3.Security.KeyPassphrase=|string`

// New cria a CPE de fábrica.
func New(url, user, pass, serial string) *CPE {
	jar, _ := cookiejar.New(nil)
	c := &CPE{URL: url, User: user, Pass: pass, Update: "1.16.0 Build 261201", client: &http.Client{Jar: jar, Timeout: time.Minute},
		Dev: cwmp.DeviceID{Manufacturer: "MERCUSYS", OUI: "00EBD8", ProductClass: "MR30G", SerialNumber: serial}}
	c.Reset()
	return c
}

// Reset volta ao padrão de fábrica (guardando o endereço do ACS).
func (c *CPE) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	sw := ""
	if v := c.vals["Device.DeviceInfo.SoftwareVersion"]; v != nil {
		sw = v.Value
	}
	c.order, c.vals, c.started = nil, map[string]*cwmp.ParameterValue{}, time.Now()
	for _, l := range strings.Split(factory, "\n") {
		n, v, _ := strings.Cut(l, "=")
		v, t, _ := strings.Cut(v, "|")
		n = "Device." + n
		c.order = append(c.order, n)
		c.vals[n] = &cwmp.ParameterValue{Name: n, Value: v, Type: t}
	}
	if sw != "" {
		c.vals["Device.DeviceInfo.SoftwareVersion"].Value = sw
	}
	c.pending = []string{"0 BOOTSTRAP", "1 BOOT"}
}

// Dynamic volta ao padrão de fábrica em IP dinâmico, sem conexão PPPoE e sem a senha do ACS, como sai da caixa.
func (c *CPE) Dynamic() {
	c.Reset()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.User, c.Pass, c.auth = "", "", ""
	var keep []string
	for _, n := range c.order {
		if strings.HasPrefix(n, "Device.PPP.") {
			delete(c.vals, n)
			continue
		}
		keep = append(keep, n)
	}
	c.order = keep
	c.add("Device.IP.Interface.1.Enable", "1", "boolean")
	c.add("Device.IP.Interface.1.LowerLayers", "Device.Ethernet.Link.1.", "string")
	c.add("Device.DHCPv4.Client.1.Enable", "1", "boolean")
	c.add("Device.DHCPv4.Client.1.Interface", "Device.IP.Interface.1.", "string")
}

func (c *CPE) add(n, v, t string) {
	c.order = append(c.order, n)
	c.vals[n] = &cwmp.ParameterValue{Name: n, Value: v, Type: t}
}

// From faz a CPE chamar a partir deste endereço (os testes usam 127.x.x.x).
func (c *CPE) From(ip string) {
	d := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(ip)}}
	c.client.Transport = &http.Transport{DialContext: d.DialContext}
}

// Get lê um parâmetro (sem o "Device.").
func (c *CPE) Get(n string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v := c.vals["Device."+n]; v != nil {
		return v.Value
	}
	return ""
}

// Pending diz se ela volta sozinha logo (reiniciou, resetou, trocou de login).
func (c *CPE) Pending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.pending) > 0 || c.redial
}

func envelope(id, body string) string {
	return `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:soapenc="http://schemas.xmlsoap.org/soap/encoding/" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:cwmp="urn:dslforum-org:cwmp-1-0"><soap:Header><cwmp:ID soap:mustUnderstand="1">` +
		id + `</cwmp:ID></soap:Header><soap:Body>` + body + `</soap:Body></soap:Envelope>`
}

var escaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
var unescaper = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&#34;", `"`, "&#39;", "'", "&amp;", "&")

func pv(p *cwmp.ParameterValue) string {
	return `<ParameterValueStruct><Name>` + p.Name + `</Name><Value xsi:type="xsd:` + p.Type + `">` + escaper.Replace(p.Value) + `</Value></ParameterValueStruct>`
}

func (c *CPE) post(ctx context.Context, body string) (int, string, error) {
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, strings.NewReader(body))
		if err != nil {
			return 0, "", err
		}
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		res, err := c.client.Do(req)
		if err != nil {
			return 0, "", err
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode == 401 && try == 0 {
			u, _ := url.Parse(c.URL)
			c.auth = cwmp.DigestAuthorization(res.Header.Get("WWW-Authenticate"), "POST", u.RequestURI(), c.User, c.Pass)
			continue
		}
		return res.StatusCode, string(b), nil
	}
}

var (
	reID     = regexp.MustCompile(`<cwmp:ID[^>]*>([^<]*)</cwmp:ID>`)
	reName   = regexp.MustCompile(`<string>([^<]*)</string>`)
	reSet    = regexp.MustCompile(`(?s)<ParameterValueStruct><Name>([^<]*)</Name><Value[^>]*>([^<]*)</Value></ParameterValueStruct>`)
	reObject = regexp.MustCompile(`<ObjectName>([^<]*)</ObjectName>`)
	reURL    = regexp.MustCompile(`<URL>([^<]*)</URL>`)
	reKey    = regexp.MustCompile(`<CommandKey>([^<]*)</CommandKey>`)
	reSize   = regexp.MustCompile(`<FileSize>(\d+)</FileSize>`)
	reTopic  = regexp.MustCompile(`<soapenv:Body><cwmp:(\w+)`)
)

func fault(code, msg, detail string) string {
	return `<soap:Fault><faultcode>Client</faultcode><faultstring>CWMP fault</faultstring><detail><cwmp:Fault><FaultCode>` + code + `</FaultCode><FaultString>` + msg + `</FaultString>` + detail + `</cwmp:Fault></detail></soap:Fault>`
}

// Session faz uma sessão completa, do Inform ao 204.
func (c *CPE) Session(ctx context.Context, events ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	events = append(c.pending, events...)
	c.pending, c.Log, c.redial = nil, nil, false
	c.vals["Device.DeviceInfo.UpTime"].Value = strconv.Itoa(int(time.Since(c.started).Seconds()))
	c.vals["Device.ManagementServer.ConnectionRequestURL"].Value = c.ConnReqURL
	var ev, ps strings.Builder
	for _, e := range events {
		ev.WriteString("<EventStruct><EventCode>" + e + "</EventCode><CommandKey></CommandKey></EventStruct>")
	}
	for _, n := range []string{"DeviceInfo.SoftwareVersion", "DeviceInfo.HardwareVersion", "ManagementServer.ConnectionRequestURL"} {
		ps.WriteString(pv(c.vals["Device."+n]))
	}
	code, body, err := c.post(ctx, envelope("1", `<cwmp:Inform><DeviceId><Manufacturer>`+c.Dev.Manufacturer+`</Manufacturer><OUI>`+c.Dev.OUI+`</OUI><ProductClass>`+c.Dev.ProductClass+
		`</ProductClass><SerialNumber>`+c.Dev.SerialNumber+`</SerialNumber></DeviceId><Event>`+ev.String()+`</Event><MaxEnvelopes>1</MaxEnvelopes><CurrentTime>`+time.Now().Format("2006-01-02T15:04:05")+
		`</CurrentTime><RetryCount>0</RetryCount><ParameterList>`+ps.String()+`</ParameterList></cwmp:Inform>`))
	if err != nil {
		return err
	}
	if code != 200 {
		return fmt.Errorf("Inform: HTTP %d %s", code, body)
	}
	if c.done != "" {
		if code, body, err = c.post(ctx, envelope("2", c.done)); err != nil || code != 200 || !strings.Contains(body, "TransferCompleteResponse") {
			return fmt.Errorf("TransferComplete: %d %v", code, err)
		}
		c.done = ""
	}
	next := ""
	for i := 0; i < 60; i++ {
		if code, body, err = c.post(ctx, next); err != nil {
			return err
		}
		if code == 204 {
			return nil
		}
		m, id := reTopic.FindStringSubmatch(body), reID.FindStringSubmatch(body)
		if code != 200 || m == nil || id == nil {
			return fmt.Errorf("sessão: HTTP %d %s", code, body)
		}
		c.Log = append(c.Log, m[1])
		if f := c.OnRPC; f != nil {
			f(m[1])
		}
		next = envelope(id[1], c.answer(ctx, m[1], body))
	}
	return fmt.Errorf("sessão longa demais: %v", c.Log)
}

func (c *CPE) answer(ctx context.Context, method, body string) string {
	switch method {
	case "GetParameterValues":
		var b strings.Builder
		for _, m := range reName.FindAllStringSubmatch(body, -1) {
			n := 0
			for _, k := range c.order {
				if k == m[1] || strings.HasSuffix(m[1], ".") && strings.HasPrefix(k, m[1]) {
					v := *c.vals[k]
					if strings.HasSuffix(k, "Password") || strings.HasSuffix(k, "KeyPassphrase") {
						v.Value = "" // como as CPEs de verdade, não mostra senha
					}
					b.WriteString(pv(&v))
					n++
				}
			}
			if n == 0 { // caminho que ela não tem
				return fault("9005", "Invalid parameter name", "")
			}
		}
		return `<cwmp:GetParameterValuesResponse><ParameterList>` + b.String() + `</ParameterList></cwmp:GetParameterValuesResponse>`
	case "SetParameterValues":
		xs := reSet.FindAllStringSubmatch(body, -1)
		for _, m := range xs {
			if c.vals[m[1]] == nil || c.Refuse != "" && strings.Contains(m[1], c.Refuse) {
				return fault("9003", "Invalid arguments", `<SetParameterValuesFault><ParameterName>`+m[1]+`</ParameterName><FaultCode>9007</FaultCode><FaultString>Invalid parameter value</FaultString></SetParameterValuesFault>`)
			}
		}
		for _, m := range xs {
			c.vals[m[1]].Value = unescaper.Replace(m[2])
			switch m[1] {
			case "Device.ManagementServer.Username":
				c.User = c.vals[m[1]].Value
			case "Device.ManagementServer.Password":
				c.Pass = c.vals[m[1]].Value
			}
			c.redial = c.redial || strings.HasPrefix(m[1], "Device.PPP.")
		}
		return `<cwmp:SetParameterValuesResponse><Status>0</Status></cwmp:SetParameterValuesResponse>`
	case "AddObject":
		if m := reObject.FindStringSubmatch(body); m != nil && m[1] == "Device.PPP.Interface." && c.Refuse != "AddObject" {
			p := m[1] + "4."
			for _, x := range []string{"Enable=0|boolean", "Username=|string", "Password=|string", "ConnectionStatus=Connected|string", "LowerLayers=|string"} {
				n, v, _ := strings.Cut(x, "=")
				v, t, _ := strings.Cut(v, "|")
				c.add(p+n, v, t)
			}
			return `<cwmp:AddObjectResponse><InstanceNumber>4</InstanceNumber><Status>0</Status></cwmp:AddObjectResponse>`
		}
		return fault("9005", "Invalid parameter name", "")
	case "DeleteObject":
		if m := reObject.FindStringSubmatch(body); m != nil {
			c.order = slices.DeleteFunc(c.order, func(n string) bool { return strings.HasPrefix(n, m[1]) })
			for n := range c.vals {
				if strings.HasPrefix(n, m[1]) {
					delete(c.vals, n)
				}
			}
		}
		return `<cwmp:DeleteObjectResponse><Status>0</Status></cwmp:DeleteObjectResponse>`
	case "Reboot":
		c.started, c.pending = time.Now(), []string{"1 BOOT", "M Reboot"}
		return `<cwmp:RebootResponse/>`
	case "FactoryReset":
		c.mu.Unlock()
		c.Reset()
		c.mu.Lock()
		return `<cwmp:FactoryResetResponse/>`
	case "Download":
		code, msg := "0", ""
		if err := c.download(ctx, body); err != nil {
			code, msg = "9010", err.Error()
		} else {
			c.vals["Device.DeviceInfo.SoftwareVersion"].Value = c.Update
			c.started = time.Now()
		}
		c.done = `<cwmp:TransferComplete><CommandKey>` + reKey.FindStringSubmatch(body)[1] + `</CommandKey><FaultStruct><FaultCode>` + code + `</FaultCode><FaultString>` + msg + `</FaultString></FaultStruct><StartTime>2026-12-30T10:00:00</StartTime><CompleteTime>2026-12-30T10:01:00</CompleteTime></cwmp:TransferComplete>`
		c.pending = []string{"1 BOOT", "7 TRANSFER COMPLETE", "M Download"}
		return `<cwmp:DownloadResponse><Status>1</Status><StartTime>0001-01-01T00:00:00Z</StartTime><CompleteTime>0001-01-01T00:00:00Z</CompleteTime></cwmp:DownloadResponse>`
	}
	return fault("9000", "Method not supported", "")
}

func (c *CPE) download(ctx context.Context, body string) error {
	if c.Update == "" {
		return fmt.Errorf("Download failure")
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, unescaper.Replace(reURL.FindStringSubmatch(body)[1]), nil)
	res, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	h := sha256.New()
	n, err := io.Copy(h, res.Body)
	if err != nil || res.StatusCode != 200 || strconv.FormatInt(n, 10) != reSize.FindStringSubmatch(body)[1] {
		return fmt.Errorf("HTTP %d, %d bytes", res.StatusCode, n)
	}
	c.Got = hex.EncodeToString(h.Sum(nil))
	return nil
}

// ConnReq atende o Connection Request com as credenciais que o ACS gravou e chama call.
func (c *CPE) ConnReq(call func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a := &cwmp.Auth{User: c.Get("ManagementServer.ConnectionRequestUsername"), Pass: c.Get("ManagementServer.ConnectionRequestPassword"), Secret: []byte("vcpe")}
		if !a.Check(r) {
			a.Challenge(w)
			return
		}
		w.WriteHeader(http.StatusOK)
		call()
	})
}
