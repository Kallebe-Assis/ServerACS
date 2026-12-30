// Package drivers traduz os parâmetros TR-069 de cada família de CPE para as chaves padronizadas do QuasarACS
// (roteiro §14). Um driver é um JSON: o que pedir (collect), onde achar cada métrica (map, com * curinga e
// conversão), tabelas de hosts e Wi-Fi, onde gravar (write) e os objetos de diagnóstico.
//
// Ordem de escolha: drivers enviados pelo provedor (banco) antes dos embutidos; dentro de cada grupo, o de maior
// prioridade cujo fabricante/classe/firmware/modelo de dados casem. Sempre há um genérico (TR-098 ou TR-181).
package drivers

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

//go:embed builtin/*.json
var builtinFS embed.FS

// Field diz onde achar uma métrica.
type Field struct {
	Paths          []string `json:"paths"`
	Transform      string   `json:"transform"`
	PreferNonEmpty bool     `json:"prefer_nonempty,omitempty"`
	PreferNonZero  bool     `json:"prefer_nonzero,omitempty"`
	Prefer         string   `json:"prefer,omitempty"`       // valor preferido quando há várias instâncias ("Connected")
	PublicFirst    bool     `json:"public_first,omitempty"` // IP: prefere o que não é privado/loopback
}

// Table descreve uma tabela (Hosts, WLANConfiguration/AccessPoint).
type Table struct {
	Mode      string `json:"mode,omitempty"`
	Table     string `json:"table"`
	MAC       string `json:"mac,omitempty"`
	Hostname  string `json:"hostname,omitempty"`
	IP        string `json:"ip,omitempty"`
	Interface string `json:"interface,omitempty"`
	Active    string `json:"active,omitempty"`
	SSID      string `json:"ssid,omitempty"`
	Clients   string `json:"clients,omitempty"`
	Channel   string `json:"channel,omitempty"`
	Enabled   string `json:"enabled,omitempty"`
	Standard  string `json:"standard,omitempty"`
	Password  string `json:"password,omitempty"` // Wi-Fi: campo da senha, se a CPE não usa o padrão
}

// Driver é a definição completa.
type Driver struct {
	Slug         string            `json:"slug"`
	Name         string            `json:"name"`
	Status       string            `json:"status"` // homologated | community | generic
	DataModel    string            `json:"data_model"`
	Manufacturer string            `json:"manufacturer"`
	ProductClass string            `json:"product_class"`
	Firmware     string            `json:"firmware"`
	Priority     int               `json:"priority"`
	Version      string            `json:"version"`
	Notes        string            `json:"notes,omitempty"`
	Collect      []string          `json:"collect"`
	Map          map[string]Field  `json:"map"`
	Hosts        *Table            `json:"hosts,omitempty"`
	WiFi         *Table            `json:"wifi,omitempty"`
	Write        map[string]string `json:"write"`
	Diagnostics  map[string]string `json:"diagnostics,omitempty"`
	Source       string            `json:"source"` // builtin | upload

	reMan, reProd, reFw *regexp.Regexp
	compiled            map[string][]*regexp.Regexp
}

// Parse valida e prepara um driver (JSON enviado ou embutido).
func Parse(raw []byte) (*Driver, error) {
	var d Driver
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, fmt.Errorf("JSON do driver inválido: %w", err)
	}
	if err := d.prepare(); err != nil {
		return nil, err
	}
	return &d, nil
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

func (d *Driver) prepare() error {
	if !slugRe.MatchString(d.Slug) {
		return fmt.Errorf("slug do driver inválido %q (minúsculas, números, . _ -)", d.Slug)
	}
	if d.DataModel != "" && d.DataModel != "tr098" && d.DataModel != "tr181" {
		return fmt.Errorf("driver %s: data_model deve ser tr098, tr181 ou vazio", d.Slug)
	}
	if len(d.Collect) == 0 || len(d.Collect) > 40 {
		return fmt.Errorf("driver %s: collect precisa de 1 a 40 caminhos", d.Slug)
	}
	for _, c := range d.Collect {
		if !strings.HasPrefix(c, "InternetGatewayDevice.") && !strings.HasPrefix(c, "Device.") {
			return fmt.Errorf("driver %s: caminho fora do modelo de dados %q", d.Slug, c)
		}
	}
	var err error
	if d.reMan, err = optRe(d.Manufacturer); err != nil {
		return fmt.Errorf("driver %s manufacturer: %w", d.Slug, err)
	}
	if d.reProd, err = optRe(d.ProductClass); err != nil {
		return fmt.Errorf("driver %s product_class: %w", d.Slug, err)
	}
	if d.reFw, err = optRe(d.Firmware); err != nil {
		return fmt.Errorf("driver %s firmware: %w", d.Slug, err)
	}
	d.compiled = map[string][]*regexp.Regexp{}
	for k, f := range d.Map {
		if _, ok := transforms[f.Transform]; !ok {
			return fmt.Errorf("driver %s: conversão desconhecida %q em %s", d.Slug, f.Transform, k)
		}
		for _, p := range f.Paths {
			d.compiled[k] = append(d.compiled[k], Glob(p))
		}
	}
	if d.Status == "" {
		d.Status = "community"
	}
	return nil
}

func optRe(s string) (*regexp.Regexp, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	return regexp.Compile("(?i)" + s)
}

// Glob converte "a.*.b" em regex ancorada, sem diferenciar maiúsculas (* casa qualquer coisa, inclusive pontos).
func Glob(p string) *regexp.Regexp {
	return regexp.MustCompile("(?i)^" + strings.ReplaceAll(regexp.QuoteMeta(p), `\*`, ".*") + "$")
}

// Matches diz se o driver serve para a CPE.
func (d *Driver) Matches(id cwmp.DeviceID, softwareVersion, dataModel string) bool {
	if d.DataModel != "" && dataModel != "" && d.DataModel != dataModel {
		return false
	}
	if d.reMan != nil && !d.reMan.MatchString(id.Manufacturer) && !d.reMan.MatchString(id.OUI) {
		return false
	}
	if d.reProd != nil && !d.reProd.MatchString(id.ProductClass) {
		return false
	}
	if d.reFw != nil && !d.reFw.MatchString(softwareVersion) {
		return false
	}
	return true
}

// Registry guarda os drivers carregados (embutidos + enviados).
type Registry struct {
	mu      sync.RWMutex
	list    []*Driver
	builtin []*Driver
}

// Builtin devolve os drivers embutidos no binário.
func Builtin() ([]*Driver, error) {
	ents, err := builtinFS.ReadDir("builtin")
	if err != nil {
		return nil, err
	}
	var out []*Driver
	for _, e := range ents {
		raw, err := builtinFS.ReadFile("builtin/" + e.Name())
		if err != nil {
			return nil, err
		}
		d, err := Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		d.Source = "builtin"
		out = append(out, d)
	}
	return out, nil
}

// NewRegistry cria o registro com os embutidos.
func NewRegistry() (*Registry, error) {
	b, err := Builtin()
	if err != nil {
		return nil, err
	}
	r := &Registry{builtin: b}
	r.Set(nil, b)
	return r, nil
}

// SetUploaded troca os drivers enviados pelo provedor (mantém os embutidos).
func (r *Registry) SetUploaded(uploaded []*Driver) {
	r.mu.RLock()
	b := r.builtin
	r.mu.RUnlock()
	r.Set(uploaded, append([]*Driver{}, b...))
}

// Set troca a lista (enviados primeiro, depois embutidos; cada grupo por prioridade).
func (r *Registry) Set(uploaded, builtin []*Driver) {
	sortP := func(l []*Driver) {
		sort.SliceStable(l, func(i, j int) bool { return l[i].Priority > l[j].Priority })
	}
	sortP(uploaded)
	sortP(builtin)
	list := append(append([]*Driver{}, uploaded...), builtin...)
	r.mu.Lock()
	r.list = list
	r.mu.Unlock()
}

// All devolve a lista atual.
func (r *Registry) All() []*Driver {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]*Driver{}, r.list...)
}

// Get devolve o driver pelo slug.
func (r *Registry) Get(slug string) *Driver {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, d := range r.list {
		if d.Slug == slug {
			return d
		}
	}
	return nil
}

// Match escolhe o driver da CPE. Nunca devolve nil enquanto houver os genéricos.
func (r *Registry) Match(id cwmp.DeviceID, softwareVersion, dataModel string) *Driver {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, d := range r.list {
		if d.Matches(id, softwareVersion, dataModel) {
			return d
		}
	}
	if len(r.list) > 0 {
		return r.list[len(r.list)-1]
	}
	return nil
}

// ---- extração ----

// Result são os valores padronizados lidos de uma coleta.
type Result struct {
	Values map[string]any `json:"values"` // chave padronizada → número (float64/int64) ou texto
	Hosts  []Host         `json:"hosts,omitempty"`
	WiFi   []WiFi         `json:"wifi,omitempty"`
}

// Host é um dispositivo na LAN/Wi-Fi da CPE.
type Host struct {
	MAC       string `json:"mac"`
	Hostname  string `json:"hostname,omitempty"`
	IP        string `json:"ip,omitempty"`
	Interface string `json:"interface,omitempty"`
	Active    bool   `json:"active"`
}

// WiFi é uma rede (SSID) com a contagem de clientes e a banda deduzida.
type WiFi struct {
	Index   string `json:"index"`
	SSID    string `json:"ssid,omitempty"`
	Band    string `json:"band,omitempty"` // 2.4 | 5 | 6 | ""
	Channel int    `json:"channel,omitempty"`
	Auto    bool   `json:"auto_channel,omitempty"`
	Enabled bool   `json:"enabled"`
	Clients int    `json:"clients"`

	ssidPath, radioPath string // TR-181: onde ficam o nome e o rádio desta rede
}

// Float lê um valor numérico do resultado.
func (r *Result) Float(k string) (float64, bool) {
	switch v := r.Values[k].(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	}
	return 0, false
}

// Int lê um inteiro do resultado.
func (r *Result) Int(k string) (int64, bool) {
	switch v := r.Values[k].(type) {
	case int64:
		return v, true
	case float64:
		return int64(v), true
	}
	return 0, false
}

// Str lê um texto do resultado.
func (r *Result) Str(k string) string {
	if s, ok := r.Values[k].(string); ok {
		return s
	}
	return ""
}

// Extract aplica o driver a uma lista de parâmetros (Inform + respostas do GetParameterValues).
func (d *Driver) Extract(params []cwmp.ParameterValue) *Result {
	res := &Result{Values: map[string]any{}}
	for key, f := range d.Map {
		res.pick(key, f, d.compiled[key], params)
	}
	if t, ok := res.Int("mem_total"); ok && t > 0 {
		if fr, ok := res.Int("mem_free"); ok && fr >= 0 && fr <= t {
			if _, has := res.Values["mem_pct"]; !has {
				res.Values["mem_pct"] = math.Round(float64(t-fr)*1000/float64(t)) / 10
			}
		}
	}
	if d.Hosts != nil {
		res.Hosts = extractHosts(d.Hosts, params)
	}
	if d.WiFi != nil {
		if d.WiFi.Mode == "tr181" {
			res.WiFi = extractWiFi181(d.WiFi, params)
		} else {
			res.WiFi = extractWiFi098(d.WiFi, params)
		}
	}
	return res
}

func (res *Result) pick(key string, f Field, res2 []*regexp.Regexp, params []cwmp.ParameterValue) {
	tr := transforms[f.Transform]
	var cands []any
	for _, re := range res2 { // ordem dos caminhos = prioridade
		for _, p := range params {
			if !re.MatchString(p.Name) {
				continue
			}
			v, ok := tr(p.Value)
			if !ok {
				continue
			}
			cands = append(cands, v)
		}
		if len(cands) > 0 && !f.PreferNonEmpty && !f.PreferNonZero && f.Prefer == "" && !f.PublicFirst {
			break
		}
	}
	if len(cands) == 0 {
		return
	}
	chosen := cands[0]
	for _, c := range cands {
		switch {
		case f.Prefer != "":
			if s, _ := c.(string); strings.EqualFold(s, f.Prefer) {
				res.Values[key] = c
				return
			}
		case f.PreferNonEmpty:
			if s, _ := c.(string); s != "" {
				res.Values[key] = c
				return
			}
		case f.PreferNonZero:
			if n, _ := c.(int64); n != 0 {
				res.Values[key] = c
				return
			}
		case f.PublicFirst:
			if s, _ := c.(string); s != "" {
				if a, err := netip.ParseAddr(s); err == nil && !a.IsPrivate() && !a.IsLoopback() && !a.IsLinkLocalUnicast() {
					res.Values[key] = c
					return
				}
			}
		}
	}
	res.Values[key] = chosen
}

// rows agrupa "<prefixo><i>.<campo>" em linhas por índice.
func rows(prefix string, params []cwmp.ParameterValue) (map[string]map[string]string, []string) {
	out := map[string]map[string]string{}
	var order []string
	for _, p := range params {
		if !strings.HasPrefix(p.Name, prefix) {
			continue
		}
		rest := p.Name[len(prefix):]
		idx, field, ok := strings.Cut(rest, ".")
		if !ok || idx == "" {
			continue
		}
		if _, err := strconv.Atoi(idx); err != nil {
			continue
		}
		if out[idx] == nil {
			out[idx] = map[string]string{}
			order = append(order, idx)
		}
		out[idx][field] = p.Value
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, _ := strconv.Atoi(order[i])
		b, _ := strconv.Atoi(order[j])
		return a < b
	})
	return out, order
}

func extractHosts(t *Table, params []cwmp.ParameterValue) []Host {
	rs, order := rows(t.Table, params)
	var out []Host
	for _, i := range order {
		r := rs[i]
		mac, ok := normMAC(r[t.MAC])
		if !ok {
			continue
		}
		h := Host{MAC: mac, Hostname: r[t.Hostname], IP: r[t.IP], Interface: r[t.Interface], Active: true}
		if v, ok := r[t.Active]; ok {
			h.Active, _ = parseBool(v)
		}
		out = append(out, h)
		if len(out) >= 256 {
			break
		}
	}
	return out
}

func bandOf(channel int, hint string) string {
	h := strings.ToLower(hint)
	switch {
	case strings.Contains(h, "6g"):
		return "6"
	case strings.Contains(h, "5g") || strings.Contains(h, "802.11ac") || strings.Contains(h, "a/n/ac") || h == "a":
		return "5"
	case strings.Contains(h, "2.4"):
		return "2.4"
	}
	switch {
	case channel >= 1 && channel <= 14:
		return "2.4"
	case channel >= 32 && channel <= 177:
		return "5"
	}
	return ""
}

func extractWiFi098(t *Table, params []cwmp.ParameterValue) []WiFi {
	rs, order := rows(t.Table, params)
	var out []WiFi
	for _, i := range order {
		r := rs[i]
		w := WiFi{Index: i, SSID: r[t.SSID]}
		w.Channel, _ = strconv.Atoi(r[t.Channel])
		w.Clients, _ = strconv.Atoi(r[t.Clients])
		w.Enabled, _ = parseBool(r[t.Enabled])
		w.Auto, _ = parseBool(r["AutoChannelEnable"])
		w.Band = bandOf(w.Channel, r[t.Standard])
		out = append(out, w)
	}
	return out
}

func extractWiFi181(t *Table, params []cwmp.ParameterValue) []WiFi {
	aps, order := rows(t.Table, params)
	ssids, _ := rows("Device.WiFi.SSID.", params)
	radios, _ := rows("Device.WiFi.Radio.", params)
	refIdx := func(ref, prefix string) string {
		ref = strings.TrimSuffix(strings.TrimSpace(strings.Split(ref, ",")[0]), ".")
		if strings.HasPrefix(ref, prefix) {
			return strings.TrimPrefix(ref, prefix)
		}
		return ""
	}
	var out []WiFi
	for _, i := range order {
		ap := aps[i]
		w := WiFi{Index: i}
		w.Clients, _ = strconv.Atoi(ap[t.Clients])
		w.Enabled, _ = parseBool(ap[t.Enabled])
		si := refIdx(ap["SSIDReference"], "Device.WiFi.SSID.")
		if si == "" {
			si = i
		}
		s := ssids[si]
		if s != nil {
			w.SSID, w.ssidPath = s["SSID"], "Device.WiFi.SSID."+si+"."
			ri := refIdx(s["LowerLayers"], "Device.WiFi.Radio.")
			if ri == "" {
				ri = si
			}
			if rd := radios[ri]; rd != nil {
				w.radioPath = "Device.WiFi.Radio." + ri + "."
				w.Auto, _ = parseBool(rd["AutoChannelEnable"])
				w.Channel, _ = strconv.Atoi(rd["Channel"])
				w.Band = bandOf(w.Channel, rd["OperatingFrequencyBand"])
			}
		}
		out = append(out, w)
	}
	return out
}

// ---- conversões ----

type transformFunc func(string) (any, bool)

var transforms = map[string]transformFunc{
	"string":      func(s string) (any, bool) { return s, true },
	"int":         tInt,
	"percent":     tPercent,
	"auto_dbm":    tAutoDBM,
	"dbm":         scaled(1),
	"dbm_div10":   scaled(10),
	"dbm_div1000": scaled(1000),
	"uw_to_dbm":   powerToDBM(1e-3), // valor em µW
	"uw01_to_dbm": powerToDBM(1e-4), // valor em 0,1 µW
	"mw_to_dbm":   powerToDBM(1),    // valor em mW
	"temp_auto":   tTemp,
	"ip":          tIP,
	"mac":         func(s string) (any, bool) { m, ok := normMAC(s); return m, ok },
	"bool":        func(s string) (any, bool) { b, ok := parseBool(s); return b, ok },
}

func parseNum(s string) (float64, bool) {
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.ToLower(s)), "dbm"))
	s = strings.TrimSuffix(strings.TrimSpace(s), "%")
	s = strings.TrimSuffix(strings.TrimSpace(s), "c")
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

func tInt(s string) (any, bool) {
	f, ok := parseNum(s)
	if !ok {
		return nil, false
	}
	return int64(f), true
}

func tPercent(s string) (any, bool) {
	f, ok := parseNum(s)
	if !ok || f < 0 || f > 100 {
		return nil, false
	}
	return round2(f), true
}

func scaled(div float64) transformFunc {
	return func(s string) (any, bool) {
		f, ok := parseNum(s)
		if !ok {
			return nil, false
		}
		v := f / div
		if v < -60 || v > 15 {
			return nil, false
		}
		return round2(v), true
	}
}

func powerToDBM(unitMW float64) transformFunc {
	return func(s string) (any, bool) {
		f, ok := parseNum(s)
		if !ok || f <= 0 {
			return nil, false
		}
		v := 10 * math.Log10(f*unitMW)
		if v < -60 || v > 15 {
			return nil, false
		}
		return round2(v), true
	}
}

// tAutoDBM: potência óptica em unidade desconhecida (driver genérico). Negativo: dBm, décimos ou milésimos de dBm
// pela magnitude. Positivo pequeno (≤ 10): dBm. Positivo maior: potência linear em 0,1 µW (o mais comum nas ONTs);
// se o resultado sair da faixa plausível (−40…+10 dBm), tenta µW. Zero ou vazio = sem leitura (sem fibra).
func tAutoDBM(s string) (any, bool) {
	f, ok := parseNum(s)
	if !ok || f == 0 {
		return nil, false
	}
	plaus := func(v float64) bool { return v >= -45 && v <= 10 }
	switch {
	case f < 0 && f >= -60:
		return round2(f), true
	case f < -60 && f >= -600:
		return round2(f / 10), true
	case f < -600 && f >= -60000:
		return round2(f / 1000), true
	case f > 0 && f <= 10:
		return round2(f), true
	case f > 10:
		if v := 10 * math.Log10(f*1e-4); plaus(v) {
			return round2(v), true
		}
		if v := 10 * math.Log10(f*1e-3); plaus(v) {
			return round2(v), true
		}
	}
	return nil, false
}

// tTemp: °C; valores grandes vêm em 1/256 °C (SFF-8472) ou décimos.
func tTemp(s string) (any, bool) {
	f, ok := parseNum(s)
	if !ok {
		return nil, false
	}
	switch {
	case f > 2000:
		f /= 256
	case f > 150:
		f /= 10
	}
	if f < -40 || f > 150 {
		return nil, false
	}
	return round2(f), true
}

func tIP(s string) (any, bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || a.IsUnspecified() {
		return nil, false
	}
	return a.String(), true
}

func normMAC(s string) (string, bool) {
	h := strings.Map(func(r rune) rune {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
			return r
		case r >= 'A' && r <= 'F':
			return r + 32
		}
		return -1
	}, s)
	if len(h) != 12 || h == "000000000000" {
		return "", false
	}
	return h[0:2] + ":" + h[2:4] + ":" + h[4:6] + ":" + h[6:8] + ":" + h[8:10] + ":" + h[10:12], true
}

func parseBool(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on", "enabled", "up":
		return true, true
	case "0", "false", "no", "off", "disabled", "down":
		return false, true
	}
	return false, false
}
