package drivers

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

// Recuperação: o roteador resetado está em IP dinâmico e a conexão PPPoE pode nem existir. Só roda na rede de
// recuperação, depois de liberado: numa rede normal, trocar o IP dinâmico por PPPoE derrubaria quem usa IP dinâmico
// de propósito (o roteador atrás de uma ONU com PPPoE).

// NewObject é o lugar do número que a CPE dá ao objeto criado. Um login digitado nunca tem este caractere.
const NewObject = "\x01"

// RecoveryPlan é o que gravar. Add vazio = a conexão já existe. Alt é a versão mínima, para a CPE que recusar a completa.
type RecoveryPlan struct {
	Add         string
	Values, Alt []cwmp.ParameterValue
}

// RecoveryReads: o que ler antes.
func RecoveryReads(dataModel string) []string {
	if dataModel == "tr181" {
		return []string{"Device.PPP.Interface.", "Device.Ethernet.", "Device.IP.Interface.", "Device.DHCPv4.Client."}
	}
	return []string{"InternetGatewayDevice.WANDevice.", "InternetGatewayDevice.Layer3Forwarding."}
}

var (
	errNoWAN   = errors.New("não achei a conexão de internet deste roteador; configure o PPPoE nele pelo menu do aparelho")
	errManyWAN = errors.New("este roteador tem mais de uma conexão em IP dinâmico e não dá para saber qual é a da internet")
	dhcpRe     = regexp.MustCompile(`^(Device\.DHCPv4\.Client\.\d+\.)Enable$`)
	ipRe       = regexp.MustCompile(`^(Device\.IP\.Interface\.\d+\.)LowerLayers$`)
	wanIPRe    = regexp.MustCompile(`^(InternetGatewayDevice\.WANDevice\.\d+\.WANConnectionDevice\.\d+\.)WANIPConnection\.\d+\.`)
)

func dot(s string) string {
	s = strings.TrimSpace(strings.Split(s, ",")[0])
	if s == "" {
		return ""
	}
	return strings.TrimSuffix(s, ".") + "."
}

// PlanRecovery monta a troca do IP dinâmico pelo PPPoE.
func PlanRecovery(params []cwmp.ParameterValue, c PPPoEChange) (*RecoveryPlan, error) {
	conn, err := findPPP(params)
	if err != nil && !errors.Is(err, errNoPPP) {
		return nil, err
	}
	have := newWriter(params)
	str := func(n, v string) cwmp.ParameterValue { return typed(have, n, v, "string") }
	yes := func(n string) cwmp.ParameterValue { return typed(have, n, "1", "boolean") }
	no := func(n string) cwmp.ParameterValue { return typed(have, n, "0", "boolean") }
	login := func(p string) []cwmp.ParameterValue {
		return []cwmp.ParameterValue{str(p+"Username", c.Username), str(p+"Password", c.Password)}
	}
	out := &RecoveryPlan{}
	withVLAN := func(at string) error {
		if c.VLAN == 0 {
			return nil
		}
		v := vlanPath(have, at)
		if v == "" {
			return errors.New("este roteador não mostra onde fica a VLAN; nada foi gravado")
		}
		x := typed(have, v, strconv.Itoa(c.VLAN), "unsignedInt")
		out.Values = append(out.Values, x)
		if out.Alt != nil {
			out.Alt = append(out.Alt, x)
		}
		return nil
	}
	val := func(n string) string { return have.have[n].Value }

	if conn != nil && strings.HasPrefix(conn.path, "Device.") || conn == nil && have.hasPrefix("Device.") {
		// quem está em IP dinâmico hoje
		dhcp, wan, err := dhcpWAN(params, have)
		if err != nil {
			return nil, err
		}
		used := "" // a interface IP que já anda sobre o PPP
		if conn != nil {
			for _, p := range params {
				if m := ipRe.FindStringSubmatch(p.Name); m != nil && dot(p.Value) == conn.path {
					used = m[1]
				}
			}
		}
		if used != "" {
			out.Values = append(login(conn.path), yes(conn.path+"Enable"))
			out.Alt = append(login(conn.path), yes(conn.path+"Enable"))
			if have.has(used + "Enable") {
				out.Values = append(out.Values, yes(used+"Enable"))
			}
			if dhcp != "" {
				out.Values = append(out.Values, no(dhcp+"Enable"))
			}
			return out, withVLAN(conn.path)
		}
		if wan == "" || dot(val(wan+"LowerLayers")) == "" {
			if conn != nil { // há uma conexão PPPoE e nada mais que se possa mexer com segurança
				out.Values = append(login(conn.path), yes(conn.path+"Enable"))
				return out, withVLAN(conn.path)
			}
			return nil, errNoWAN
		}
		ppp := "Device.PPP.Interface." + NewObject + "."
		if conn != nil {
			ppp = conn.path
		} else {
			out.Add = "Device.PPP.Interface."
		}
		link := val(wan + "LowerLayers")
		ref := ppp
		if !strings.HasSuffix(strings.TrimSpace(link), ".") { // cada marca escreve a referência de um jeito: usa o dela
			ref = strings.TrimSuffix(ppp, ".")
		}
		out.Values = append(login(ppp), str(ppp+"LowerLayers", link), yes(ppp+"Enable"), str(wan+"LowerLayers", ref), no(dhcp+"Enable"))
		return out, withVLAN(wan)
	}

	// TR-098
	at := map[string]string{} // conexão → dispositivo
	for _, p := range params {
		if m := wanIPRe.FindStringSubmatch(p.Name); m != nil {
			at[m[0]] = m[1]
		}
	}
	var ip []string
	for p := range at {
		on, _ := parseBool(val(p + "Enable"))
		if a := val(p + "AddressingType"); !on || a != "" && !strings.EqualFold(a, "DHCP") || strings.Contains(strings.ToLower(val(p+"ConnectionType")), "bridge") {
			continue
		}
		if _, s := serviceList(params, p); s != "" && !strings.Contains(strings.ToUpper(s), "INTERNET") {
			continue // conexão de gerência ou de telefone
		}
		ip = append(ip, p)
	}
	if len(ip) > 1 {
		return nil, errManyWAN
	}
	ppp := ""
	if conn != nil {
		ppp = conn.path
	} else {
		if len(ip) == 0 {
			return nil, errNoWAN
		}
		out.Add = at[ip[0]] + "WANPPPConnection."
		ppp = out.Add + NewObject + "."
	}
	out.Values = append(login(ppp), yes(ppp+"Enable"))
	out.Alt = append(login(ppp), yes(ppp+"Enable"))
	if conn == nil {
		out.Values = append(out.Values, str(ppp+"ConnectionType", "IP_Routed"), yes(ppp+"NATEnabled"))
		if k, s := serviceList(params, ip[0]); s != "" {
			out.Values = append(out.Values, str(ppp+k, s))
		}
	}
	if len(ip) == 1 {
		out.Values, out.Alt = append(out.Values, no(ip[0]+"Enable")), append(out.Alt, no(ip[0]+"Enable"))
		const def = "InternetGatewayDevice.Layer3Forwarding.DefaultConnectionService"
		if d := val(def); d != "" && dot(d) == ip[0] {
			ref := ppp
			if !strings.HasSuffix(d, ".") {
				ref = strings.TrimSuffix(ppp, ".")
			}
			out.Values = append(out.Values, str(def, ref))
		}
	}
	return out, withVLAN(ppp)
}

// Fill troca o lugar do número pelo que a CPE deu.
func Fill(vs []cwmp.ParameterValue, n string) []cwmp.ParameterValue {
	out := make([]cwmp.ParameterValue, len(vs))
	for i, v := range vs {
		v.Name, v.Value = strings.ReplaceAll(v.Name, NewObject, n), strings.ReplaceAll(v.Value, NewObject, n)
		out[i] = v
	}
	return out
}

func typed(w *writer, n, v, typ string) cwmp.ParameterValue {
	if cur, ok := w.have[n]; ok && cur.Type != "" {
		typ = cur.Type
	}
	return cwmp.ParameterValue{Name: n, Value: v, Type: typ}
}

// dhcpWAN acha o cliente DHCP ligado e a interface IP dele ("" se nenhum).
func dhcpWAN(params []cwmp.ParameterValue, w *writer) (client, wan string, err error) {
	var all []string
	for _, p := range params {
		if m := dhcpRe.FindStringSubmatch(p.Name); m != nil {
			if on, _ := parseBool(p.Value); on && strings.HasPrefix(w.have[m[1]+"Interface"].Value, "Device.IP.Interface.") {
				all = append(all, m[1])
			}
		}
	}
	if len(all) > 1 {
		var bound []string
		for _, c := range all {
			if strings.EqualFold(w.have[c+"DHCPStatus"].Value, "Bound") {
				bound = append(bound, c)
			}
		}
		if all = bound; len(all) != 1 {
			return "", "", errManyWAN
		}
	}
	if len(all) == 0 {
		return "", "", nil
	}
	return all[0], dot(w.have[all[0]+"Interface"].Value), nil
}

func serviceList(params []cwmp.ParameterValue, conn string) (key, value string) {
	for _, p := range params {
		if strings.HasPrefix(p.Name, conn) && strings.HasSuffix(p.Name, "ServiceList") {
			return p.Name[len(conn):], p.Value
		}
	}
	return "", ""
}

func (w *writer) hasPrefix(p string) bool {
	for n := range w.have {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}
