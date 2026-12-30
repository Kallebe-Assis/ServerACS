package drivers

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

// Gravações pedidas no painel. As funções daqui recebem o que a CPE acabou de responder e devolvem só o que muda:
// os caminhos vêm da própria CPE (cada marca numera redes e conexões de um jeito) e o tipo é o que ela informou.

// WiFiChange é o que mudar numa rede. Index é o da coleta; Band ("2.4" ou "5") escolhe a rede principal da banda,
// para a configuração automática, que não conhece os índices. Nil = não mexer; Channel 0 = automático.
type WiFiChange struct {
	Index    string  `json:"index,omitempty"`
	Band     string  `json:"band,omitempty"`
	Main     bool    `json:"main,omitempty"` // é a rede principal da banda (não a de visitantes)
	SSID     *string `json:"ssid,omitempty"`
	Password *string `json:"password,omitempty"`
	Channel  *int    `json:"channel,omitempty"`
	Enabled  *bool   `json:"enabled,omitempty"`
}

// PPPoEChange é o login novo da conexão PPPoE. VLAN 0 = não mexer; Password vazia = não mexer.
type PPPoEChange struct {
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	VLAN     int    `json:"vlan,omitempty"`
}

// Check valida o pedido antes de ele ir para a fila.
func (c WiFiChange) Check() error {
	if c.SSID == nil && c.Password == nil && c.Channel == nil && c.Enabled == nil {
		return errors.New("Nada para mudar nesta rede.")
	}
	if c.SSID != nil {
		if len(*c.SSID) == 0 || len(*c.SSID) > 32 || strings.ContainsFunc(*c.SSID, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return errors.New("O nome da rede precisa ter de 1 a 32 caracteres (acentos contam em dobro).")
		}
	}
	if c.Password != nil {
		if len(*c.Password) < 8 || len(*c.Password) > 63 || !ascii(*c.Password) {
			return errors.New("A senha do Wi-Fi precisa ter de 8 a 63 caracteres, sem acentos.")
		}
	}
	if c.Channel != nil && !validChannel(c.Band, *c.Channel) {
		return errors.New("Canal inválido para esta banda.")
	}
	return nil
}

// Check valida o login PPPoE.
func (c PPPoEChange) Check() error {
	if c.Username == "" || len(c.Username) > 64 || !ascii(c.Username) || strings.Contains(c.Username, " ") {
		return errors.New("O login PPPoE precisa ter de 1 a 64 caracteres, sem espaços nem acentos.")
	}
	if len(c.Password) > 64 || !ascii(c.Password) {
		return errors.New("A senha PPPoE pode ter até 64 caracteres, sem acentos.")
	}
	if c.VLAN < 0 || c.VLAN > 4094 {
		return errors.New("A VLAN vai de 1 a 4094.")
	}
	return nil
}

func ascii(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r > '~' })
}

func validChannel(band string, n int) bool {
	low := n >= 1 && n <= 13
	high := (n >= 36 && n <= 64 || n >= 100 && n <= 144) && n%4 == 0 || n >= 149 && n <= 165 && n%4 == 1
	switch band {
	case "2.4":
		return n == 0 || low
	case "5":
		return n == 0 || high
	}
	return n == 0 || low || high
}

type writer struct {
	have map[string]cwmp.ParameterValue
	out  []cwmp.ParameterValue
}

func newWriter(params []cwmp.ParameterValue) *writer {
	w := &writer{have: make(map[string]cwmp.ParameterValue, len(params))}
	for _, p := range params {
		w.have[p.Name] = p
	}
	return w
}

func (w *writer) has(n string) bool { _, ok := w.have[n]; return ok }

// set grava se for diferente do atual. Repetido no mesmo pedido (duas redes no mesmo rádio) entra uma vez só.
func (w *writer) set(name, value, typ string) {
	cur, ok := w.have[name]
	if ok && cur.Type != "" {
		typ = cur.Type
	}
	if typ == "boolean" {
		a, okA := parseBool(cur.Value)
		b, _ := parseBool(value)
		if ok && okA && a == b {
			return
		}
	} else if ok && cur.Value == value {
		return
	}
	w.secret(name, value, typ)
}

// secret grava sempre: a CPE não mostra a senha atual, então não dá para saber se já é igual.
func (w *writer) secret(name, value, typ string) {
	if cur, ok := w.have[name]; ok && cur.Type != "" {
		typ = cur.Type
	}
	for i := range w.out {
		if w.out[i].Name == name {
			w.out[i].Value = value
			return
		}
	}
	w.out = append(w.out, cwmp.ParameterValue{Name: name, Value: value, Type: typ})
}

func (w *writer) first(names ...string) string {
	for _, n := range names {
		if w.has(n) {
			return n
		}
	}
	return ""
}

// WiFiReads: o que ler antes de gravar o Wi-Fi (um caminho por pedido; a CPE pode não ter algum).
func (d *Driver) WiFiReads() []string {
	if d.WiFi == nil {
		return nil
	}
	if d.WiFi.Mode == "tr181" {
		return []string{"Device.WiFi.SSID.", "Device.WiFi.Radio.", d.WiFi.Table}
	}
	return []string{d.WiFi.Table}
}

// WiFiWrite monta a gravação. Com skipSame, a rede que já tem o nome pedido fica como está (configuração automática
// repetida não troca de novo a senha, que não dá para ler).
func (d *Driver) WiFiWrite(params []cwmp.ParameterValue, changes []WiFiChange, skipSame bool) ([]cwmp.ParameterValue, error) {
	if d.WiFi == nil {
		return nil, errors.New("o driver desta CPE não conhece o Wi-Fi dela")
	}
	var nets []WiFi
	if d.WiFi.Mode == "tr181" {
		nets = extractWiFi181(d.WiFi, params)
	} else {
		nets = extractWiFi098(d.WiFi, params)
	}
	w := newWriter(params)
	for _, c := range changes {
		n := findNet(nets, c)
		if n == nil {
			if c.Index == "" {
				continue // a CPE não tem essa banda
			}
			return nil, fmt.Errorf("a rede %s não existe mais nesta CPE; sincronize e tente de novo", c.Index)
		}
		if skipSame && c.SSID != nil && *c.SSID == n.SSID {
			continue
		}
		base := d.WiFi.Table + n.Index + "."
		ssid, enable, radio := base+d.WiFi.SSID, []string{base + d.WiFi.Enabled}, base
		if d.WiFi.Mode == "tr181" {
			if n.ssidPath == "" {
				return nil, fmt.Errorf("a CPE não informou o nome da rede %s", n.Index)
			}
			ssid, radio = n.ssidPath+"SSID", n.radioPath
			enable = append(enable, n.ssidPath+"Enable")
		}
		if c.SSID != nil {
			w.set(ssid, *c.SSID, "string")
		}
		if c.Password != nil {
			w.password(d.WiFi, base, *c.Password)
		}
		if c.Enabled != nil {
			for i, e := range enable {
				if i == 0 || w.has(e) {
					w.set(e, strconv.FormatBool(*c.Enabled), "boolean")
				}
			}
		}
		if c.Channel != nil {
			if radio == "" {
				return nil, fmt.Errorf("a CPE não informou o rádio da rede %s", n.Index)
			}
			auto := radio + "AutoChannelEnable"
			switch {
			case *c.Channel == 0 && !w.has(auto):
				return nil, errors.New("esta CPE não tem canal automático")
			case *c.Channel == 0:
				w.set(auto, "true", "boolean")
			default:
				if w.has(auto) {
					w.set(auto, "false", "boolean")
				}
				w.set(radio+"Channel", strconv.Itoa(*c.Channel), "unsignedInt")
			}
		}
	}
	return w.out, nil
}

// password grava a senha e, se a rede está aberta, liga o WPA2 (senão a senha nova não teria efeito).
func (w *writer) password(t *Table, base, pass string) {
	if t.Mode == "tr181" {
		sec := base + "Security."
		if m := w.have[sec+"ModeEnabled"]; m.Value == "None" || strings.HasPrefix(m.Value, "WEP") {
			w.set(sec+"ModeEnabled", "WPA2-Personal", "string")
		}
		name := base + t.Password
		if t.Password == "" {
			if name = w.first(sec+"KeyPassphrase", sec+"PreSharedKey"); name == "" {
				name = sec + "KeyPassphrase"
			}
		}
		w.secret(name, pass, "string")
		return
	}
	if b := w.have[base+"BeaconType"]; b.Value == "None" || b.Value == "Basic" {
		w.set(base+"BeaconType", "11i", "string")
		for k, v := range map[string]string{"IEEE11iEncryptionModes": "AESEncryption", "IEEE11iAuthenticationMode": "PSKAuthentication"} {
			if w.has(base + k) {
				w.set(base+k, v, "string")
			}
		}
	}
	name := base + t.Password
	if t.Password == "" {
		if name = w.first(base+"PreSharedKey.1.KeyPassphrase", base+"KeyPassphrase", base+"PreSharedKey.1.PreSharedKey"); name == "" {
			name = base + "KeyPassphrase"
		}
	}
	w.secret(name, pass, "string")
}

// findNet acha a rede pelo índice ou, sem ele, a principal da banda.
func findNet(nets []WiFi, c WiFiChange) *WiFi {
	if c.Index == "" {
		return MainNet(nets, c.Band)
	}
	return NetByIndex(nets, c.Index)
}

// NetByIndex acha a rede pelo índice.
func NetByIndex(nets []WiFi, index string) *WiFi {
	for i := range nets {
		if nets[i].Index == index {
			return &nets[i]
		}
	}
	return nil
}

// MainNet: a rede principal da banda é a primeira ligada; se nenhuma, a primeira.
func MainNet(nets []WiFi, band string) *WiFi {
	var first *WiFi
	for i := range nets {
		n := &nets[i]
		if n.Band != band {
			continue
		}
		if n.Enabled {
			return n
		}
		if first == nil {
			first = n
		}
	}
	return first
}

// ---- PPPoE ----

var pppRe = regexp.MustCompile(`^(Device\.PPP\.Interface\.\d+\.|InternetGatewayDevice\.WANDevice\.\d+\.WANConnectionDevice\.\d+\.WANPPPConnection\.\d+\.)(.+)$`)

// PPPoEReads: o que ler antes de mexer no PPPoE.
func PPPoEReads(dataModel string) []string {
	if dataModel == "tr181" {
		return []string{"Device.PPP.Interface.", "Device.Ethernet."}
	}
	return []string{"InternetGatewayDevice.WANDevice."}
}

type pppConn struct {
	path   string
	fields map[string]string
}

func (c pppConn) up() bool {
	s := c.fields["ConnectionStatus"]
	return strings.EqualFold(s, "Connected") || s == "" && strings.EqualFold(c.fields["Status"], "Up")
}

var errNoPPP = errors.New("esta CPE não tem uma conexão PPPoE criada; crie a conexão nela primeiro")

// findPPP acha a conexão da internet. Na dúvida entre duas, recusa: mexer na errada derrubaria a gerência.
func findPPP(params []cwmp.ParameterValue) (*pppConn, error) {
	var all []pppConn
	at := map[string]int{}
	for _, p := range params {
		m := pppRe.FindStringSubmatch(p.Name)
		if m == nil {
			continue
		}
		i, ok := at[m[1]]
		if !ok {
			i = len(all)
			at[m[1]] = i
			all = append(all, pppConn{path: m[1], fields: map[string]string{}})
		}
		all[i].fields[m[2]] = p.Value
	}
	if len(all) == 0 {
		return nil, errNoPPP
	}
	for _, keep := range []func(pppConn) bool{
		func(c pppConn) bool { return c.fields["Username"] != "" },
		func(c pppConn) bool {
			for k, v := range c.fields {
				if strings.HasSuffix(k, "ServiceList") && !strings.Contains(strings.ToUpper(v), "INTERNET") {
					return false
				}
			}
			return true
		},
		pppConn.up,
		func(c pppConn) bool { b, _ := parseBool(c.fields["Enable"]); return b },
	} {
		if len(all) == 1 {
			break
		}
		var some []pppConn
		for _, c := range all {
			if keep(c) {
				some = append(some, c)
			}
		}
		if len(some) > 0 {
			all = some
		}
	}
	if len(all) > 1 {
		return nil, errors.New("esta CPE tem mais de uma conexão PPPoE e não dá para saber qual é a da internet")
	}
	return &all[0], nil
}

// PPPoEState: login atual, se a conexão está de pé e há quantos segundos (-1 = a CPE não diz).
func PPPoEState(params []cwmp.ParameterValue) (user string, up bool, secs int, err error) {
	c, err := findPPP(params)
	if err != nil {
		return "", false, -1, err
	}
	secs = -1
	for _, k := range []string{"Uptime", "LastChange"} {
		if n, err := strconv.Atoi(c.fields[k]); err == nil {
			secs = n
			break
		}
	}
	return c.fields["Username"], c.up(), secs, nil
}

// PPPoEWrite monta a gravação do login (e da VLAN, se pedida).
func PPPoEWrite(params []cwmp.ParameterValue, c PPPoEChange, skipSame bool) ([]cwmp.ParameterValue, error) {
	conn, err := findPPP(params)
	if err != nil {
		return nil, err
	}
	w := newWriter(params)
	vlan := ""
	if c.VLAN > 0 {
		if vlan = vlanPath(w, conn.path); vlan == "" {
			return nil, errors.New("esta CPE não mostra a VLAN da conexão PPPoE; nada foi gravado")
		}
	}
	same := conn.fields["Username"] == c.Username
	if !(skipSame && same) {
		w.set(conn.path+"Username", c.Username, "string")
		if c.Password != "" {
			w.secret(conn.path+"Password", c.Password, "string")
		}
	}
	if vlan != "" {
		w.set(vlan, strconv.Itoa(c.VLAN), "unsignedInt")
	}
	return w.out, nil
}

var vlanRe = regexp.MustCompile(`(?i)(^|\.)X_[^.]+.*VLAN_?(ID)?(MARK)?$`)

// vlanPath acha onde está a VLAN da conexão: no TR-181 segue as camadas até a VLANTermination; no TR-098 é sempre
// extensão do fabricante, aceita só se houver exatamente uma na mesma conexão.
func vlanPath(w *writer, ppp string) string {
	if strings.HasPrefix(ppp, "Device.") {
		at := ppp
		for i := 0; i < 6; i++ {
			low := strings.TrimSpace(strings.Split(w.have[at+"LowerLayers"].Value, ",")[0])
			if low == "" {
				return ""
			}
			at = strings.TrimSuffix(low, ".") + "."
			if strings.HasPrefix(at, "Device.Ethernet.VLANTermination.") && w.has(at+"VLANID") {
				return at + "VLANID"
			}
		}
		return ""
	}
	i := strings.Index(ppp, "WANPPPConnection.")
	found := func(prefix string) (out []string) {
		for n, p := range w.have {
			if strings.HasPrefix(n, prefix) && vlanRe.MatchString(n[len(prefix):]) {
				if _, err := strconv.Atoi(p.Value); err == nil {
					out = append(out, n)
				}
			}
		}
		return
	}
	for _, prefix := range []string{ppp, ppp[:i]} {
		if xs := found(prefix); len(xs) == 1 {
			return xs[0]
		} else if len(xs) > 1 {
			return ""
		}
	}
	return ""
}
