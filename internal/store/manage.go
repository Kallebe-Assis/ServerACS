package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
)

// ConfigTTL: prazo de uma configuração automática esperando a CPE. As ações pedidas por uma pessoa vencem em 30
// minutos: trocar o Wi-Fi do cliente horas depois do pedido surpreenderia.
const ConfigTTL = "24 hours"

// WiFiTask e a PPPoEChange são o conteúdo cifrado (secret_enc) das ações de configuração.
type WiFiTask struct {
	Networks []drivers.WiFiChange `json:"networks"`
	Auto     bool                 `json:"auto,omitempty"` // configuração automática: não repete o que já está certo
}

// PPPoETask é o login novo.
type PPPoETask struct {
	drivers.PPPoEChange
	Auto bool `json:"auto,omitempty"`
}

// Seal cifra o conteúdo de uma ação.
func (s *Store) Seal(v any) []byte {
	b, _ := json.Marshal(v)
	return s.Box.SealString(string(b))
}

// Open decifra o conteúdo de uma ação.
func (s *Store) Open(b []byte, v any) error {
	if len(b) == 0 {
		return errors.New("a ação não tem mais o conteúdo")
	}
	t, err := s.Box.OpenString(b)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(t), v)
}

// PublicWiFi: o que pode aparecer na tela e na auditoria (diz que a senha muda, não qual é).
func PublicWiFi(cs []drivers.WiFiChange) []map[string]any {
	out := []map[string]any{}
	for _, c := range cs {
		m := map[string]any{}
		if c.Index != "" {
			m["index"] = c.Index
		}
		if c.Band != "" {
			m["band"] = c.Band
		}
		if c.SSID != nil {
			m["ssid"] = *c.SSID
		}
		if c.Password != nil {
			m["password"] = true
		}
		if c.Channel != nil {
			m["channel"] = *c.Channel
		}
		if c.Enabled != nil {
			m["enabled"] = *c.Enabled
		}
		out = append(out, m)
	}
	return out
}

// PublicPPPoE: idem para o login.
func PublicPPPoE(c drivers.PPPoEChange) map[string]any {
	m := map[string]any{"username": c.Username}
	if c.Password != "" {
		m["password"] = true
	}
	if c.VLAN > 0 {
		m["vlan"] = c.VLAN
	}
	return m
}

// NewTask é uma ação a criar. TTL vazio = 30 minutos.
type NewTask struct {
	CPEID, Type, By, TTL string
	Params               any
	Secret               []byte
}

// AddTask põe a ação na fila da CPE.
func (s *Store) AddTask(ctx context.Context, t NewTask) (int64, error) {
	var p []byte
	if t.Params != nil {
		p, _ = json.Marshal(t.Params)
	}
	if t.TTL == "" {
		t.TTL = "30 minutes"
	}
	var id int64
	err := s.DB.QueryRow(ctx, `INSERT INTO cpe_tasks(cpe_id,type,params,secret_enc,requested_by,expires_at)
		VALUES($1,$2,$3,$4,$5, now() + $6::interval) RETURNING id`, t.CPEID, t.Type, p, t.Secret, t.By, t.TTL).Scan(&id)
	return id, err
}

// ErrTaskClosed: a ação foi cancelada ou venceu enquanto a CPE respondia.
var ErrTaskClosed = errors.New("a ação foi cancelada")

// WaitTask deixa a ação rodando por mais um prazo: a CPE recebeu e só vai confirmar depois (voltou com o login novo,
// terminou de gravar o firmware).
func (s *Store) WaitTask(ctx context.Context, id int64, ttl string, result any) error {
	res, _ := json.Marshal(result)
	tag, err := s.DB.Exec(ctx, `UPDATE cpe_tasks SET status='running', result=$2, expires_at=now() + $3::interval WHERE id=$1 AND status IN ('queued','running')`, id, res, ttl)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrTaskClosed
	}
	return err
}

// ---- configuração automática ----

// Provision é o que gravar na CPE de um serial quando ela chega.
type Provision struct {
	SSID     string `json:"ssid,omitempty"`
	WiFiPass string `json:"wifi_password,omitempty"`
	SSID5    string `json:"ssid5,omitempty"` // vazio = o mesmo nome da 2,4 GHz
	Pass5    string `json:"wifi_password5,omitempty"`
	PPPoE    string `json:"pppoe_username,omitempty"`
	PPPPass  string `json:"pppoe_password,omitempty"`
	VLAN     int    `json:"vlan,omitempty"`
}

// WiFi devolve as mudanças de Wi-Fi do cadastro.
func (p Provision) WiFi() []drivers.WiFiChange {
	if p.SSID == "" {
		return nil
	}
	ssid5, pass5 := p.SSID5, p.Pass5
	if ssid5 == "" {
		ssid5 = p.SSID
	}
	if pass5 == "" {
		pass5 = p.WiFiPass
	}
	net := func(band, ssid, pass string) drivers.WiFiChange {
		c := drivers.WiFiChange{Band: band, SSID: &ssid}
		if pass != "" {
			c.Password = &pass
		}
		return c
	}
	return []drivers.WiFiChange{net("2.4", p.SSID, p.WiFiPass), net("5", ssid5, pass5)}
}

// Login devolve a mudança de PPPoE do cadastro.
func (p Provision) Login() drivers.PPPoEChange {
	return drivers.PPPoEChange{Username: p.PPPoE, Password: p.PPPPass, VLAN: p.VLAN}
}

// FindProvision lê o cadastro de um serial (nil se não há).
func (s *Store) FindProvision(ctx context.Context, serial string) (int64, *Provision, error) {
	var id int64
	var enc []byte
	err := s.DB.QueryRow(ctx, `SELECT id, config_enc FROM provisions WHERE upper(serial)=upper($1)`, strings.TrimSpace(serial)).Scan(&id, &enc)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	var p Provision
	if err := s.Open(enc, &p); err != nil {
		return id, nil, err
	}
	return id, &p, nil
}

// QueueProvision cria as ações do cadastro para a CPE que chegou nova ou resetada. Não repete o que já está na fila.
// auto=false (Aplicar agora, no painel) grava mesmo o que parece igual.
func (s *Store) QueueProvision(ctx context.Context, cpeID, serial, by string, auto bool) (int, error) {
	pid, p, err := s.FindProvision(ctx, serial)
	if err != nil || p == nil {
		return 0, err
	}
	add := func(typ string, params map[string]any, secret []byte) (int, error) {
		var open bool
		if err := s.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cpe_tasks WHERE cpe_id=$1 AND type=$2 AND status IN ('queued','running') AND expires_at > now())`, cpeID, typ).Scan(&open); err != nil || open {
			return 0, err
		}
		params["provision"] = pid
		if _, err := s.AddTask(ctx, NewTask{CPEID: cpeID, Type: typ, By: by, TTL: ConfigTTL, Params: params, Secret: secret}); err != nil {
			return 0, err
		}
		return 1, nil
	}
	n := 0
	if w := p.WiFi(); w != nil {
		k, err := add("wifi", map[string]any{"networks": PublicWiFi(w)}, s.Seal(WiFiTask{Networks: w, Auto: auto}))
		if err != nil {
			return n, err
		}
		n += k
	}
	if p.PPPoE != "" { // por último: a CPE cai e volta com o login novo
		k, err := add("pppoe", PublicPPPoE(p.Login()), s.Seal(PPPoETask{PPPoEChange: p.Login(), Auto: auto}))
		if err != nil {
			return n, err
		}
		n += k
	}
	return n, nil
}

// SaveProvision grava o cadastro.
func (s *Store) SaveProvision(ctx context.Context, id int64, p Provision) error {
	_, err := s.DB.Exec(ctx, `UPDATE provisions SET config_enc=$2, updated_at=now() WHERE id=$1`, id, s.Seal(p))
	return err
}

// KeepProvision leva para o cadastro o que acabou de ser gravado na CPE: sem isso, um reset devolveria ao cliente a
// senha antiga.
func (s *Store) KeepProvision(ctx context.Context, serial string, change func(*Provision)) error {
	id, p, err := s.FindProvision(ctx, serial)
	if err != nil || p == nil {
		return err
	}
	before := *p
	change(p)
	if *p == before {
		return nil
	}
	return s.SaveProvision(ctx, id, *p)
}

// ---- firmware ----

// Firmware é um arquivo enviado pelo provedor.
type Firmware struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	Version      string    `json:"version"`
	Manufacturer string    `json:"manufacturer"`
	ProductClass string    `json:"product_class"`
	Hardware     string    `json:"hardware_version"`
	Size         int64     `json:"size"`
	SHA256       string    `json:"sha256"`
	By           string    `json:"uploaded_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// Fits diz se o arquivo é do mesmo fabricante, modelo e versão de hardware da CPE: firmware de outro modelo pode
// inutilizar o aparelho.
func (f *Firmware) Fits(manufacturer, productClass, hardware string) bool {
	return strings.EqualFold(f.Manufacturer, manufacturer) && strings.EqualFold(f.ProductClass, productClass) && strings.EqualFold(f.Hardware, hardware)
}

const firmwareCols = `id, name, version, manufacturer, product_class, hardware_version, size, sha256, uploaded_by, created_at`

func scanFirmware(r pgx.Row) (*Firmware, error) {
	var f Firmware
	err := r.Scan(&f.ID, &f.Name, &f.Version, &f.Manufacturer, &f.ProductClass, &f.Hardware, &f.Size, &f.SHA256, &f.By, &f.CreatedAt)
	return &f, err
}

// GetFirmware lê um firmware (nil se não existe).
func (s *Store) GetFirmware(ctx context.Context, id int64) (*Firmware, error) {
	f, err := scanFirmware(s.DB.QueryRow(ctx, `SELECT `+firmwareCols+` FROM firmwares WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return f, err
}

// FirmwareComplete diz se o arquivo está inteiro no banco (depois de restaurar um backup ele falta: não vai na cópia).
func (s *Store) FirmwareComplete(ctx context.Context, f *Firmware) (bool, error) {
	var n int64
	err := s.DB.QueryRow(ctx, `SELECT COALESCE(sum(octet_length(data)),0) FROM firmware_chunks WHERE firmware_id=$1`, f.ID).Scan(&n)
	return n == f.Size, err
}

// FirmwareChunk: tamanho de cada pedaço no banco.
const FirmwareChunk = 1 << 20

// FirmwareReader lê o arquivo do banco aos pedaços (io.ReadSeeker, para http.ServeContent atender Range).
type FirmwareReader struct {
	Ctx  context.Context
	St   *Store
	ID   int64
	Size int64

	pos  int64
	n    int64
	data []byte
}

func (r *FirmwareReader) Read(b []byte) (int, error) {
	if r.pos >= r.Size {
		return 0, io.EOF
	}
	n := r.pos / FirmwareChunk
	if r.data == nil || n != r.n {
		var d []byte
		if err := r.St.DB.QueryRow(r.Ctx, `SELECT data FROM firmware_chunks WHERE firmware_id=$1 AND n=$2`, r.ID, n).Scan(&d); err != nil {
			return 0, err
		}
		r.n, r.data = n, d
	}
	off := r.pos - n*FirmwareChunk
	if off >= int64(len(r.data)) {
		return 0, io.ErrUnexpectedEOF
	}
	k := copy(b, r.data[off:])
	r.pos += int64(k)
	return k, nil
}

// Seek implementa io.Seeker.
func (r *FirmwareReader) Seek(off int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		off += r.pos
	case io.SeekEnd:
		off += r.Size
	}
	if off < 0 {
		return 0, errors.New("posição inválida")
	}
	r.pos = off
	return off, nil
}
