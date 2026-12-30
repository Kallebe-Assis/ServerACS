// qacs-sim: simulador de CPEs TR-069 para teste de carga do QuasarACS (roteiro §19, etapa 6).
//
// Cada CPE simulada tem serial, PPPoE, sinal e hosts próprios, guarda cookie, responde ao Digest e atende a sessão
// inteira (Inform → coleta GetParameterValues → SetParameterValues → Reboot…) até o 204 do ACS.
//
//	qacs-sim -url http://127.0.0.1:7547/ -user acs -pass SENHA -n 5000 -mode storm -c 500
//	    todas as CPEs mandam "1 BOOT" de uma vez (volta de energia num bairro): mede vazão, latência e 503
//	qacs-sim -url … -n 20000 -mode steady -interval 300 -duration 15m -c 2000
//	    cada CPE informa a cada ~interval s (com espalhamento), como em produção
//	qacs-sim -url … -mode live -interval 20
//	    uma CPE só, que guarda o que gravam nela, atende o Connection Request e baixa firmware: para usar o painel
//	    sem um aparelho
//
// No Linux cada CPE usa um IP de origem próprio em 127.x.y.z (-spread-ips), como na rede real; no Windows só
// 127.0.0.1 costuma funcionar (use -spread-ips=false).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/signal"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
	"github.com/Kallebe-Assis/ServerACS/internal/vcpe"
)

var (
	flURL      = flag.String("url", "http://127.0.0.1:7547/", "URL da porta CWMP")
	flUser     = flag.String("user", "acs", "usuário do ACS")
	flPass     = flag.String("pass", "", "senha do ACS")
	flN        = flag.Int("n", 1000, "quantidade de CPEs")
	flStart    = flag.Int("start", 0, "primeiro índice (para rodar vários simuladores sem repetir serial)")
	flMode     = flag.String("mode", "storm", "storm (todas de uma vez), steady (informe periódico) live (uma CPE que guarda o que gravam) ou reset (roteador resetado, sem senha, na rede de recuperação)")
	flC        = flag.Int("c", 200, "sessões simultâneas no máximo (storm)")
	flInterval = flag.Int("interval", 300, "intervalo de informe em segundos (steady)")
	flDuration = flag.Duration("duration", 10*time.Minute, "duração (steady)")
	flSpread   = flag.Bool("spread-ips", true, "um IP de origem 127.x.y.z por CPE")
	flRetry    = flag.Bool("honor-retry", false, "storm: após 503, esperar o Retry-After e tentar de novo (lento; por padrão tenta de novo em 2–10 s)")
	flJSON     = flag.String("json", "", "grava o resumo final em JSON neste arquivo")
	flOUI      = flag.String("oui", "5A1A00", "OUI das CPEs")
	flBadSig   = flag.Float64("bad-signal", 0.03, "fração de CPEs com sinal crítico")
	flFrom     = flag.String("from", "127.0.9.10", "reset: endereço de onde o roteador chama até receber o PPPoE")
	flHosts    = flag.Int("hosts", 3, "dispositivos na LAN por CPE")
)

type stats struct {
	mu         sync.Mutex
	lat        []time.Duration // sessão completa (Inform → 204)
	informLat  []time.Duration // só o Inform
	sessions   atomic.Int64
	errors     atomic.Int64
	busy       atomic.Int64 // 503
	dialRetry  atomic.Int64 // conexão recusada e tentada de novo
	authFail   atomic.Int64
	rpc        sync.Map // método → *atomic.Int64
	lastErr    atomic.Value
	inFlight   atomic.Int64
	maxInFight atomic.Int64
}

func (s *stats) add(total, inform time.Duration) {
	s.mu.Lock()
	s.lat = append(s.lat, total)
	s.informLat = append(s.informLat, inform)
	s.mu.Unlock()
	s.sessions.Add(1)
}

func (s *stats) countRPC(m string) {
	v, _ := s.rpc.LoadOrStore(m, &atomic.Int64{})
	v.(*atomic.Int64).Add(1)
}

func pct(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	i := int(float64(len(d)-1) * p)
	return d[i]
}

type summary struct {
	Mode        string         `json:"mode"`
	CPEs        int            `json:"cpes"`
	Elapsed     string         `json:"elapsed"`
	Sessions    int64          `json:"sessions"`
	PerSecond   float64        `json:"sessions_per_s"`
	PerMinute   float64        `json:"informs_per_min"`
	Errors      int64          `json:"errors"`
	Busy503     int64          `json:"busy_503"`
	DialRetry   int64          `json:"dial_retries"`
	AuthFail    int64          `json:"auth_fail"`
	SessionP50  string         `json:"session_p50"`
	SessionP95  string         `json:"session_p95"`
	SessionP99  string         `json:"session_p99"`
	SessionMax  string         `json:"session_max"`
	InformP50   string         `json:"inform_p50"`
	InformP95   string         `json:"inform_p95"`
	InformP99   string         `json:"inform_p99"`
	MaxInFlight int64          `json:"max_in_flight"`
	RPCs        map[string]int `json:"rpcs"`
	LastError   string         `json:"last_error,omitempty"`
}

func (s *stats) summary(mode string, n int, el time.Duration) summary {
	s.mu.Lock()
	lat := append([]time.Duration(nil), s.lat...)
	inf := append([]time.Duration(nil), s.informLat...)
	s.mu.Unlock()
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	sort.Slice(inf, func(i, j int) bool { return inf[i] < inf[j] })
	r := func(d time.Duration) string { return d.Round(time.Millisecond).String() }
	out := summary{Mode: mode, CPEs: n, Elapsed: el.Round(time.Second).String(), Sessions: s.sessions.Load(),
		Errors: s.errors.Load(), Busy503: s.busy.Load(), DialRetry: s.dialRetry.Load(), AuthFail: s.authFail.Load(), MaxInFlight: s.maxInFight.Load(),
		SessionP50: r(pct(lat, .5)), SessionP95: r(pct(lat, .95)), SessionP99: r(pct(lat, .99)), InformP50: r(pct(inf, .5)),
		InformP95: r(pct(inf, .95)), InformP99: r(pct(inf, .99)), RPCs: map[string]int{}}
	if len(lat) > 0 {
		out.SessionMax = r(lat[len(lat)-1])
	}
	if el > 0 {
		out.PerSecond = float64(out.Sessions) / el.Seconds()
		out.PerMinute = out.PerSecond * 60
	}
	s.rpc.Range(func(k, v any) bool { out.RPCs[k.(string)] = int(v.(*atomic.Int64).Load()); return true })
	if e, ok := s.lastErr.Load().(string); ok {
		out.LastError = e
	}
	return out
}

// ---- CPE simulada ----

type cpe struct {
	idx       int
	serial    string
	pppoe     string
	rx        float64
	temp      float64
	uptime    int
	client    *http.Client
	auth      string
	booted    bool
	reboot    bool
	dialFails int
}

func newCPE(i int) *cpe {
	r := rand.New(rand.NewPCG(uint64(i), 7547))
	c := &cpe{idx: i, serial: fmt.Sprintf("SIM%08d", i), pppoe: fmt.Sprintf("cliente%06d@provedor", i),
		rx: -14 - r.Float64()*10, temp: 38 + r.Float64()*20, uptime: r.IntN(864000)}
	if r.Float64() < *flBadSig {
		c.rx = -28 - r.Float64()*3
	}
	jar, _ := cookiejar.New(nil)
	d := &net.Dialer{Timeout: 10 * time.Second}
	if *flSpread {
		d.LocalAddr = &net.TCPAddr{IP: net.IPv4(127, byte(1+i>>16&0x7f), byte(i>>8), byte(i))}
	}
	c.client = &http.Client{Jar: jar, Timeout: 60 * time.Second, Transport: &http.Transport{DialContext: d.DialContext,
		MaxIdleConnsPerHost: 1, IdleConnTimeout: 30 * time.Second, DisableCompression: true}}
	return c
}

const env0 = `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/" xmlns:soapenc="http://schemas.xmlsoap.org/soap/encoding/" xmlns:xsd="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:cwmp="urn:dslforum-org:cwmp-1-0"><soap:Header><cwmp:ID soap:mustUnderstand="1">%s</cwmp:ID></soap:Header><soap:Body>%s</soap:Body></soap:Envelope>`

func pv(n, v, t string) string {
	return `<ParameterValueStruct><Name>` + n + `</Name><Value xsi:type="xsd:` + t + `">` + v + `</Value></ParameterValueStruct>`
}

func (c *cpe) inform(events ...string) string {
	var ev strings.Builder
	for _, e := range events {
		ev.WriteString("<EventStruct><EventCode>" + e + "</EventCode><CommandKey></CommandKey></EventStruct>")
	}
	ip := fmt.Sprintf("100.%d.%d.%d", 64+c.idx>>16&0x3f, c.idx>>8&0xff, c.idx&0xff)
	params := pv("InternetGatewayDevice.DeviceInfo.SoftwareVersion", "V9.0.10P1N2", "string") +
		pv("InternetGatewayDevice.DeviceInfo.HardwareVersion", "V9.0", "string") +
		pv("InternetGatewayDevice.ManagementServer.ConnectionRequestURL", "http://"+ip+":58000/cr", "string") +
		pv("InternetGatewayDevice.WANDevice.1.WANConnectionDevice.1.WANPPPConnection.1.ExternalIPAddress", ip, "string")
	body := `<cwmp:Inform><DeviceId><Manufacturer>SIMULADOR</Manufacturer><OUI>` + *flOUI + `</OUI><ProductClass>SIM-ONU</ProductClass><SerialNumber>` + c.serial + `</SerialNumber></DeviceId>
<Event soapenc:arrayType="cwmp:EventStruct[` + strconv.Itoa(len(events)) + `]">` + ev.String() + `</Event><MaxEnvelopes>1</MaxEnvelopes><CurrentTime>` + time.Now().Format("2006-01-02T15:04:05") + `</CurrentTime><RetryCount>0</RetryCount>
<ParameterList soapenc:arrayType="cwmp:ParameterValueStruct[4]">` + params + `</ParameterList></cwmp:Inform>`
	return fmt.Sprintf(env0, strconv.Itoa(rand.IntN(1e6)), body)
}

// leafs: árvore TR-098 que a CPE "tem" (a coleta pede caminhos parciais; devolvemos os que casam).
func (c *cpe) leafs() [][3]string {
	p := "InternetGatewayDevice."
	wan := p + "WANDevice.1."
	ppp := wan + "WANConnectionDevice.1.WANPPPConnection.1."
	jit := rand.Float64()*0.6 - 0.3
	l := [][3]string{
		{p + "DeviceInfo.UpTime", strconv.Itoa(c.uptime), "unsignedInt"},
		{p + "DeviceInfo.SoftwareVersion", "V9.0.10P1N2", "string"},
		{p + "DeviceInfo.X_ZTE-COM_Temperature", fmt.Sprintf("%.1f", c.temp), "string"},
		{p + "DeviceInfo.MemoryStatus.Total", "262144", "unsignedInt"},
		{p + "DeviceInfo.MemoryStatus.Free", strconv.Itoa(90000 + rand.IntN(60000)), "unsignedInt"},
		{p + "DeviceInfo.ProcessStatus.CPUUsage", strconv.Itoa(rand.IntN(40)), "unsignedInt"},
		{p + "ManagementServer.PeriodicInformInterval", "300", "unsignedInt"},
		{p + "ManagementServer.ConnectionRequestUsername", "", "string"},
		{wan + "X_ZTE-COM_WANPONInterfaceConfig.RXPower", fmt.Sprintf("%.2f", c.rx+jit), "string"},
		{wan + "X_ZTE-COM_WANPONInterfaceConfig.TXPower", fmt.Sprintf("%.2f", 2.1+jit/3), "string"},
		{wan + "X_ZTE-COM_WANPONInterfaceConfig.Temperature", fmt.Sprintf("%.1f", c.temp), "string"},
		{ppp + "Username", c.pppoe, "string"},
		{ppp + "ConnectionStatus", "Connected", "string"},
		{ppp + "Uptime", strconv.Itoa(c.uptime - 30), "unsignedInt"},
		{ppp + "ExternalIPAddress", fmt.Sprintf("100.%d.%d.%d", 64+c.idx>>16&0x3f, c.idx>>8&0xff, c.idx&0xff), "string"},
		{ppp + "MACAddress", fmt.Sprintf("5a:1a:00:%02x:%02x:%02x", c.idx>>16&0xff, c.idx>>8&0xff, c.idx&0xff), "string"},
		{ppp + "Stats.EthernetBytesReceived", strconv.Itoa(c.uptime * 9000), "unsignedInt"},
		{ppp + "Stats.EthernetBytesSent", strconv.Itoa(c.uptime * 1500), "unsignedInt"},
		{p + "LANDevice.1.WLANConfiguration.1.SSID", fmt.Sprintf("CASA_%d", c.idx), "string"},
		{p + "LANDevice.1.WLANConfiguration.1.Channel", strconv.Itoa(1 + c.idx%11), "unsignedInt"},
		{p + "LANDevice.1.WLANConfiguration.1.Enable", "1", "boolean"},
		{p + "LANDevice.1.WLANConfiguration.1.TotalAssociations", strconv.Itoa(*flHosts), "unsignedInt"},
		{p + "LANDevice.1.WLANConfiguration.5.SSID", fmt.Sprintf("CASA_%d_5G", c.idx), "string"},
		{p + "LANDevice.1.WLANConfiguration.5.Channel", "36", "unsignedInt"},
		{p + "LANDevice.1.WLANConfiguration.5.Enable", "1", "boolean"},
	}
	for h := 1; h <= *flHosts; h++ {
		hp := fmt.Sprintf("%sLANDevice.1.Hosts.Host.%d.", p, h)
		l = append(l,
			[3]string{hp + "MACAddress", fmt.Sprintf("aa:bb:%02x:%02x:%02x:%02x", c.idx>>8&0xff, c.idx&0xff, h, 1), "string"},
			[3]string{hp + "IPAddress", fmt.Sprintf("192.168.1.%d", 10+h), "string"},
			[3]string{hp + "HostName", fmt.Sprintf("celular-%d", h), "string"},
			[3]string{hp + "Active", "1", "boolean"},
			[3]string{hp + "InterfaceType", "802.11", "string"})
	}
	return l
}

var reName = regexp.MustCompile(`<string>([^<]*)</string>`)

func (c *cpe) gpvResponse(id string, req []byte) string {
	var names []string
	for _, m := range reName.FindAllSubmatch(req, -1) {
		names = append(names, string(m[1]))
	}
	var b strings.Builder
	n := 0
	for _, l := range c.leafs() {
		for _, want := range names {
			if l[0] == want || (strings.HasSuffix(want, ".") && strings.HasPrefix(l[0], want)) {
				b.WriteString(pv(l[0], l[1], l[2]))
				n++
				break
			}
		}
	}
	body := fmt.Sprintf(`<cwmp:GetParameterValuesResponse><ParameterList soapenc:arrayType="cwmp:ParameterValueStruct[%d]">%s</ParameterList></cwmp:GetParameterValuesResponse>`, n, b.String())
	return fmt.Sprintf(env0, id, body)
}

// post manda um corpo e trata o Digest (401 → refaz com credencial).
func (c *cpe) post(ctx context.Context, st *stats, body string) (int, []byte, http.Header, error) {
	for try := 0; try < 2; try++ {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, *flURL, strings.NewReader(body))
		req.Header.Set("Content-Type", "text/xml; charset=utf-8")
		req.Header.Set("SOAPAction", "")
		if c.auth != "" {
			req.Header.Set("Authorization", c.auth)
		}
		res, err := c.client.Do(req)
		if err != nil {
			return 0, nil, nil, err
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode == 401 && try == 0 {
			c.auth = cwmp.DigestAuthorization(res.Header.Get("WWW-Authenticate"), "POST", "/", *flUser, *flPass)
			continue
		}
		if res.StatusCode == 401 {
			st.authFail.Add(1)
		}
		return res.StatusCode, b, res.Header, nil
	}
	return 0, nil, nil, nil
}

var reID = regexp.MustCompile(`<cwmp:ID[^>]*>([^<]*)</cwmp:ID>`)

// session faz uma sessão completa. Devolve retry>0 se o ACS mandou 503.
func (c *cpe) session(ctx context.Context, st *stats, events ...string) (retry time.Duration, err error) {
	if c.reboot {
		events = append(events, "1 BOOT", "M Reboot")
		c.reboot = false
		c.uptime = 0
	}
	t0 := time.Now()
	code, body, hdr, err := c.post(ctx, st, c.inform(events...))
	if err != nil {
		return 0, err
	}
	if code == 503 {
		s, _ := strconv.Atoi(hdr.Get("Retry-After"))
		return time.Duration(max(s, 1)) * time.Second, nil
	}
	if code != 200 || !strings.Contains(string(body), "InformResponse") {
		return 0, fmt.Errorf("Inform: HTTP %d %.120s", code, body)
	}
	tInform := time.Since(t0)
	next := ""
	for i := 0; i < 30; i++ {
		code, body, _, err = c.post(ctx, st, next)
		if err != nil {
			return 0, err
		}
		if code == 204 {
			st.add(time.Since(t0), tInform)
			c.uptime += *flInterval
			return 0, nil
		}
		if code != 200 {
			return 0, fmt.Errorf("sessão: HTTP %d %.120s", code, body)
		}
		id := "1"
		if m := reID.FindSubmatch(body); m != nil {
			id = string(m[1])
		}
		msg, perr := cwmp.Parse(body)
		if perr != nil {
			return 0, fmt.Errorf("XML do ACS: %v", perr)
		}
		st.countRPC(msg.Method)
		switch msg.Method {
		case "GetParameterValues":
			next = c.gpvResponse(id, body)
		case "SetParameterValues":
			next = fmt.Sprintf(env0, id, `<cwmp:SetParameterValuesResponse><Status>0</Status></cwmp:SetParameterValuesResponse>`)
		case "Reboot":
			c.reboot = true
			next = fmt.Sprintf(env0, id, `<cwmp:RebootResponse></cwmp:RebootResponse>`)
		case "GetRPCMethods":
			next = fmt.Sprintf(env0, id, `<cwmp:GetRPCMethodsResponse><MethodList soapenc:arrayType="xsd:string[3]"><string>GetParameterValues</string><string>SetParameterValues</string><string>Reboot</string></MethodList></cwmp:GetRPCMethodsResponse>`)
		default:
			next = fmt.Sprintf(env0, id, `<soap:Fault><faultcode>Client</faultcode><faultstring>CWMP fault</faultstring><detail><cwmp:Fault><FaultCode>9000</FaultCode><FaultString>Method not supported</FaultString></cwmp:Fault></detail></soap:Fault>`)
		}
	}
	return 0, fmt.Errorf("sessão longa demais")
}

// live: uma CPE com memória. Sai com Ctrl+C.
func live(ctx context.Context) error {
	c := vcpe.New(*flURL, *flUser, *flPass, fmt.Sprintf("00EBD8%06X", *flStart+0x4E58B3))
	home := *flMode != "reset"
	if !home {
		c.Dynamic()
		c.From(*flFrom)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	c.ConnReqURL = "http://" + l.Addr().String() + "/cr"
	called := make(chan struct{}, 1)
	go func() {
		_ = http.Serve(l, c.ConnReq(func() {
			select {
			case called <- struct{}{}:
			default:
			}
		}))
	}()
	fmt.Printf("CPE %s no ar, chamada em %s\n", c.Dev.SerialNumber, c.ConnReqURL)
	ev := []string{}
	for {
		if err := c.Session(ctx, ev...); err != nil && ctx.Err() == nil {
			fmt.Println("sessão:", err)
		} else if len(c.Log) > 0 {
			fmt.Println(time.Now().Format("15:04:05"), ev, c.Log)
		}
		if !home && c.Get("PPP.Interface.4.Username") != "" { // recebeu o PPPoE: volta pela rede normal
			home = true
			c.From("127.0.0.1")
		}
		wait := time.Duration(*flInterval) * time.Second
		if c.Pending() { // reiniciou, resetou ou trocou de login: volta logo
			wait = 4 * time.Second
		}
		ev = []string{"2 PERIODIC"}
		select {
		case <-ctx.Done():
			return nil
		case <-called:
			ev = []string{"6 CONNECTION REQUEST"}
		case <-time.After(wait):
		}
	}
}

func main() {
	flag.Parse()
	if *flPass == "" && *flMode != "reset" {
		fmt.Fprintln(os.Stderr, "informe -pass (senha do ACS em Adoção)")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *flMode == "live" || *flMode == "reset" {
		if err := live(ctx); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	st := &stats{}
	cpes := make([]*cpe, *flN)
	for i := range cpes {
		cpes[i] = newCPE(*flStart + i)
	}
	t0 := time.Now()
	done := make(chan struct{})
	go func() { // progresso a cada 10 s
		tk := time.NewTicker(10 * time.Second)
		defer tk.Stop()
		var last int64
		for {
			select {
			case <-done:
				return
			case <-tk.C:
				n := st.sessions.Load()
				fmt.Printf("[%5.0fs] sessões %d (+%d, %.1f/s) · em andamento %d · 503 %d · erros %d\n", time.Since(t0).Seconds(), n, n-last,
					float64(n-last)/10, st.inFlight.Load(), st.busy.Load(), st.errors.Load())
				last = n
			}
		}
	}()
	run := func(c *cpe, events ...string) time.Duration {
		f := st.inFlight.Add(1)
		for {
			m := st.maxInFight.Load()
			if f <= m || st.maxInFight.CompareAndSwap(m, f) {
				break
			}
		}
		retry, err := c.session(ctx, st, events...)
		st.inFlight.Add(-1)
		if err != nil && ctx.Err() == nil {
			var oe *net.OpError
			if errors.As(err, &oe) && oe.Op == "dial" && c.dialFails < 5 {
				// conexão recusada (fila de accept cheia no host de teste): a CPE real tenta de novo
				c.dialFails++
				st.dialRetry.Add(1)
				return time.Duration(2+rand.IntN(9)) * time.Second
			}
			st.errors.Add(1)
			st.lastErr.Store(err.Error())
		}
		if retry > 0 {
			st.busy.Add(1)
		}
		return retry
	}
	switch *flMode {
	case "storm":
		sem := make(chan struct{}, *flC)
		var wg sync.WaitGroup
		for _, c := range cpes {
			wg.Add(1)
			go func(c *cpe) {
				defer wg.Done()
				for ctx.Err() == nil {
					sem <- struct{}{}
					retry := run(c, "1 BOOT")
					<-sem
					if retry == 0 {
						return
					}
					wait := time.Duration(2+rand.IntN(9)) * time.Second
					if *flRetry {
						wait = retry
					}
					select {
					case <-ctx.Done():
					case <-time.After(wait):
					}
				}
			}(c)
		}
		wg.Wait()
	case "steady":
		end, cancel := context.WithTimeout(ctx, *flDuration)
		defer cancel()
		var wg sync.WaitGroup
		iv := time.Duration(*flInterval) * time.Second
		for _, c := range cpes {
			wg.Add(1)
			go func(c *cpe) {
				defer wg.Done()
				// primeira sessão espalhada no intervalo; depois intervalo ±5%
				wait := time.Duration(rand.Int64N(int64(iv)))
				ev := "1 BOOT"
				for {
					select {
					case <-end.Done():
						return
					case <-time.After(wait):
					}
					if retry := run(c, ev); retry > 0 {
						wait = retry
						continue
					}
					ev = "2 PERIODIC"
					wait = iv + time.Duration((rand.Float64()-0.5)*0.1*float64(iv))
				}
			}(c)
		}
		wg.Wait()
	default:
		fmt.Fprintln(os.Stderr, "modo inválido (storm ou steady)")
		os.Exit(2)
	}
	close(done)
	s := st.summary(*flMode, *flN, time.Since(t0))
	b, _ := json.MarshalIndent(s, "", "  ")
	fmt.Println(string(b))
	if *flJSON != "" {
		_ = os.WriteFile(*flJSON, b, 0o644)
	}
}
