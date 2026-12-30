package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

// ---- gestão de uma CPE ----

var manageTask = map[string]bool{"wifi": true, "pppoe": true, "firmware": true}

// manageIn: campos das ações de gestão em POST /cpes/{id}/tasks.
type manageIn struct {
	Networks   []drivers.WiFiChange `json:"networks"`
	PPPoE      drivers.PPPoEChange  `json:"pppoe"`
	FirmwareID int64                `json:"firmware_id"`
}

// manageParams valida o pedido contra o que o painel sabe da CPE. Devolve o que pode ser mostrado, o conteúdo
// cifrado (com as senhas) e, se não der, o motivo.
func (s *Server) manageParams(ctx context.Context, cpeID, typ string, in manageIn) (any, []byte, string) {
	switch typ {
	case "wifi":
		var raw []byte
		must(s.St.DB.QueryRow(ctx, `SELECT COALESCE(wifi,'[]'::jsonb) FROM cpes WHERE id=$1`, cpeID).Scan(&raw))
		var nets []drivers.WiFi
		_ = json.Unmarshal(raw, &nets)
		if len(in.Networks) == 0 || len(in.Networks) > 16 {
			return nil, nil, "Nada para mudar no Wi-Fi."
		}
		for i := range in.Networks {
			c := &in.Networks[i]
			n := drivers.NetByIndex(nets, c.Index)
			if n == nil {
				return nil, nil, "Esta rede não está na última leitura da CPE. Sincronize e tente de novo."
			}
			c.Band, c.Main = n.Band, drivers.MainNet(nets, n.Band) == n
			if err := c.Check(); err != nil {
				return nil, nil, err.Error()
			}
		}
		return map[string]any{"networks": store.PublicWiFi(in.Networks)}, s.St.Seal(store.WiFiTask{Networks: in.Networks}), ""
	case "pppoe":
		in.PPPoE.Username = strings.TrimSpace(in.PPPoE.Username)
		if err := in.PPPoE.Check(); err != nil {
			return nil, nil, err.Error()
		}
		var cur string
		must(s.St.DB.QueryRow(ctx, `SELECT pppoe_username FROM cpes WHERE id=$1`, cpeID).Scan(&cur))
		if in.PPPoE.Password == "" && in.PPPoE.Username != cur {
			return nil, nil, "Informe a senha do login novo."
		}
		if in.PPPoE.Password == "" && in.PPPoE.VLAN == 0 {
			return nil, nil, "Nada para mudar no PPPoE."
		}
		return store.PublicPPPoE(in.PPPoE), s.St.Seal(store.PPPoETask{PPPoEChange: in.PPPoE}), ""
	case "firmware":
		f, err := s.St.GetFirmware(ctx, in.FirmwareID)
		must(err)
		if f == nil {
			return nil, nil, "Este firmware não existe mais."
		}
		var man, class, hw, sw string
		must(s.St.DB.QueryRow(ctx, `SELECT manufacturer, product_class, hardware_version, software_version FROM cpes WHERE id=$1`, cpeID).Scan(&man, &class, &hw, &sw))
		if !f.Fits(man, class, hw) {
			return nil, nil, "Este firmware é de outro modelo ou de outra versão de hardware. Gravá-lo pode inutilizar o aparelho."
		}
		ok, err := s.St.FirmwareComplete(ctx, f)
		must(err)
		if !ok {
			return nil, nil, "O arquivo deste firmware não está no servidor (ele não entra nos backups). Apague e envie de novo."
		}
		return map[string]any{"firmware_id": f.ID, "name": f.Name, "version": f.Version, "from": sw}, nil, ""
	}
	return nil, nil, "Ação desconhecida."
}

// ---- arquivos de firmware ----

const maxFirmware = 256 << 20

func (s *Server) listFirmwares(w http.ResponseWriter, r *http.Request) {
	s.jsonRows(w, r, `SELECT f.id, f.name, f.version, f.manufacturer, f.product_class, f.hardware_version, f.size, f.sha256, f.uploaded_by, f.created_at,
			(SELECT COALESCE(sum(octet_length(k.data)),0) FROM firmware_chunks k WHERE k.firmware_id=f.id) = f.size AS complete,
			(SELECT count(*) FROM cpes c WHERE lower(c.manufacturer)=lower(f.manufacturer) AND lower(c.product_class)=lower(f.product_class)
				AND lower(c.hardware_version)=lower(f.hardware_version)) AS cpes
		FROM firmwares f ORDER BY f.created_at DESC`)
}

// firmwareModels: os modelos que existem no painel, cada um com uma CPE de exemplo.
func (s *Server) firmwareModels(w http.ResponseWriter, r *http.Request) {
	s.jsonRows(w, r, `SELECT min(id::text) AS cpe, max(manufacturer) AS manufacturer, max(product_class) AS product_class, max(hardware_version) AS hardware_version
		FROM cpes WHERE product_class <> '' GROUP BY lower(manufacturer), lower(product_class), lower(hardware_version) ORDER BY 2, 3, 4 LIMIT 500`)
}

// uploadFirmware: POST /firmwares?name=&version=&cpe=, com o arquivo puro no corpo. O modelo é copiado de uma CPE do
// painel: digitado à mão, um erro deixaria o arquivo servir ao aparelho errado.
func (s *Server) uploadFirmware(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.Firmware{Name: strings.TrimSpace(path.Base(strings.ReplaceAll(q.Get("name"), `\`, "/"))), Version: strings.TrimSpace(q.Get("version")), By: userOf(r).Name}
	if len(f.Name) < 2 || len(f.Name) > 150 || f.Version == "" || len(f.Version) > 80 {
		fail(w, 400, "bad_request", "Informe o arquivo e a versão.")
		return
	}
	ctx := r.Context()
	if !uuidRe.MatchString(q.Get("cpe")) || s.St.DB.QueryRow(ctx, `SELECT manufacturer, product_class, hardware_version FROM cpes WHERE id=$1`, q.Get("cpe")).
		Scan(&f.Manufacturer, &f.ProductClass, &f.Hardware) != nil || f.ProductClass == "" {
		fail(w, 400, "bad_request", "Escolha o modelo a que o firmware serve.")
		return
	}
	rc := http.NewResponseController(w) // arquivo grande passa do prazo normal do painel
	_ = rc.SetReadDeadline(time.Now().Add(20 * time.Minute))
	_ = rc.SetWriteDeadline(time.Now().Add(21 * time.Minute))
	tx, err := s.St.DB.Begin(ctx)
	must(err)
	defer tx.Rollback(ctx) //nolint:errcheck
	must(tx.QueryRow(ctx, `INSERT INTO firmwares(name,version,manufacturer,product_class,hardware_version,size,sha256,uploaded_by)
		VALUES($1,$2,$3,$4,$5,0,'',$6) RETURNING id`, f.Name, f.Version, f.Manufacturer, f.ProductClass, f.Hardware, f.By).Scan(&f.ID))
	body := http.MaxBytesReader(w, r.Body, maxFirmware)
	sum, buf := sha256.New(), make([]byte, store.FirmwareChunk)
	for n := 0; ; n++ {
		k, err := io.ReadFull(body, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			var big *http.MaxBytesError
			if errors.As(err, &big) {
				fail(w, http.StatusRequestEntityTooLarge, "too_big", "O arquivo passa de 256 MB.")
			} else {
				fail(w, 400, "bad_request", "O arquivo não chegou inteiro. Tente de novo.")
			}
			return
		}
		if k > 0 {
			sum.Write(buf[:k])
			f.Size += int64(k)
			mustExec(tx.Exec(ctx, `INSERT INTO firmware_chunks(firmware_id,n,data) VALUES($1,$2,$3)`, f.ID, n, buf[:k]))
		}
		if err != nil {
			break
		}
	}
	if f.Size < 1024 || r.ContentLength > 0 && f.Size != r.ContentLength {
		fail(w, 400, "bad_request", "O arquivo está vazio ou não chegou inteiro.")
		return
	}
	f.SHA256 = hex.EncodeToString(sum.Sum(nil))
	mustExec(tx.Exec(ctx, `UPDATE firmwares SET size=$2, sha256=$3 WHERE id=$1`, f.ID, f.Size, f.SHA256))
	must(tx.Commit(ctx))
	s.audit(r, "firmware.upload", nil, map[string]any{"name": f.Name, "version": f.Version, "manufacturer": f.Manufacturer, "product_class": f.ProductClass, "sha256": f.SHA256}, "success", "")
	writeJSON(w, http.StatusOK, map[string]any{"id": f.ID, "size": f.Size, "sha256": f.SHA256})
}

func (s *Server) deleteFirmware(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "fid"), 10, 64)
	ctx := r.Context()
	var busy bool
	must(s.St.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cpe_tasks WHERE type='firmware' AND status IN ('queued','running') AND expires_at > now()
		AND (params->>'firmware_id')::bigint=$1)`, id).Scan(&busy))
	if busy {
		fail(w, 409, "in_use", "Há CPE baixando este firmware agora. Espere terminar para apagar.")
		return
	}
	var name string
	if err := s.St.DB.QueryRow(ctx, `DELETE FROM firmwares WHERE id=$1 RETURNING name`, id).Scan(&name); err != nil {
		if !isNoRows(err) {
			must(err)
		}
		fail(w, 404, "not_found", "Este firmware não existe mais.")
		return
	}
	s.audit(r, "firmware.delete", nil, map[string]string{"name": name}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- configuração automática ----

var serialRe = regexp.MustCompile(`^[A-Za-z0-9._:-]{4,64}$`)

// listProvisions: GET /provisions?q=. O Wi-Fi e o login ficam cifrados, então a busca abre os cadastros aqui; só os
// que vão para a tela têm a CPE e as ações consultadas.
func (s *Server) listProvisions(w http.ResponseWriter, r *http.Request) {
	const show = 200
	ctx, q := r.Context(), strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	type item struct {
		ID        int64           `json:"id"`
		Serial    string          `json:"serial"`
		By        string          `json:"created_by"`
		Updated   time.Time       `json:"updated_at"`
		CPE       *string         `json:"cpe_id"`
		Man       string          `json:"manufacturer"`
		Class     string          `json:"product_class"`
		Tasks     json.RawMessage `json:"tasks"`
		SSID      string          `json:"ssid"`
		SSID5     string          `json:"ssid5"`
		PPPoE     string          `json:"pppoe_username"`
		VLAN      int             `json:"vlan"`
		HasWiFiPw bool            `json:"has_wifi_password"`
		HasPw5    bool            `json:"has_wifi_password5"`
		HasPPPPw  bool            `json:"has_pppoe_password"`
		Broken    bool            `json:"broken,omitempty"`
	}
	list, total, ids, at := []*item{}, 0, []int64{}, map[int64]*item{}
	rows, err := s.St.DB.Query(ctx, `SELECT id, serial, config_enc, created_by, updated_at FROM provisions ORDER BY updated_at DESC, id DESC`)
	must(err)
	defer rows.Close()
	for rows.Next() {
		x := &item{Tasks: json.RawMessage("[]")}
		var enc []byte
		must(rows.Scan(&x.ID, &x.Serial, &enc, &x.By, &x.Updated))
		if q == "" && total >= show {
			total++
			continue
		}
		var p store.Provision
		x.Broken = s.St.Open(enc, &p) != nil
		if q != "" && !strings.Contains(strings.ToLower(strings.Join([]string{x.Serial, p.SSID, p.SSID5, p.PPPoE}, "\n")), q) {
			continue
		}
		if total++; total > show {
			continue
		}
		x.SSID, x.SSID5, x.PPPoE, x.VLAN = p.SSID, p.SSID5, p.PPPoE, p.VLAN
		x.HasWiFiPw, x.HasPw5, x.HasPPPPw = p.WiFiPass != "", p.Pass5 != "", p.PPPPass != ""
		list, ids, at[x.ID] = append(list, x), append(ids, x.ID), x
	}
	must(rows.Err())
	rows, err = s.St.DB.Query(ctx, `SELECT p.id, c.id::text, c.manufacturer, c.product_class,
			(SELECT COALESCE(jsonb_agg(jsonb_build_object('type',t.type,'status',t.status,'result',t.result,'error_code',t.error_code,'at',t.created_at) ORDER BY t.id), '[]'::jsonb)
			 FROM (SELECT DISTINCT ON (type) * FROM cpe_tasks WHERE cpe_id=c.id AND params->>'provision' = p.id::text ORDER BY type, id DESC) t)
		FROM provisions p JOIN LATERAL (SELECT * FROM cpes WHERE upper(serial_number)=upper(p.serial) ORDER BY last_inform_at DESC NULLS LAST LIMIT 1) c ON true
		WHERE p.id = ANY($1)`, ids)
	must(err)
	defer rows.Close()
	for rows.Next() {
		var id int64
		var x item
		must(rows.Scan(&id, &x.CPE, &x.Man, &x.Class, &x.Tasks))
		at[id].CPE, at[id].Man, at[id].Class, at[id].Tasks = x.CPE, x.Man, x.Class, x.Tasks
	}
	must(rows.Err())
	writeJSON(w, http.StatusOK, map[string]any{"items": list, "total": total})
}

// saveProvision cria (POST) ou altera (PUT). Na alteração, senha em branco mantém a guardada.
func (s *Server) saveProvision(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Serial string `json:"serial"`
		store.Provision
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx, p := r.Context(), in.Provision
	p.PPPoE, in.Serial = strings.TrimSpace(p.PPPoE), strings.TrimSpace(in.Serial)
	id, _ := strconv.ParseInt(chi.URLParam(r, "pid"), 10, 64)
	if id > 0 {
		var enc []byte
		if err := s.St.DB.QueryRow(ctx, `SELECT serial, config_enc FROM provisions WHERE id=$1`, id).Scan(&in.Serial, &enc); err != nil {
			if !isNoRows(err) {
				must(err)
			}
			fail(w, 404, "not_found", "Este cadastro não existe mais.")
			return
		}
		var old store.Provision
		_ = s.St.Open(enc, &old)
		if p.WiFiPass == "" && p.SSID != "" {
			p.WiFiPass = old.WiFiPass
		}
		if p.Pass5 == "" && p.SSID != "" {
			p.Pass5 = old.Pass5
		}
		if p.PPPPass == "" && p.PPPoE == old.PPPoE {
			p.PPPPass = old.PPPPass
		}
	}
	if msg := checkProvision(in.Serial, p); msg != "" {
		fail(w, 400, "bad_request", msg)
		return
	}
	if id > 0 {
		must(s.St.SaveProvision(ctx, id, p))
	} else if err := s.St.DB.QueryRow(ctx, `INSERT INTO provisions(serial,config_enc,created_by) VALUES($1,$2,$3) RETURNING id`,
		in.Serial, s.St.Seal(p), userOf(r).Name).Scan(&id); err != nil {
		if pgCode(err) == "23505" {
			fail(w, 409, "exists", "Já existe um cadastro para este serial.")
			return
		}
		must(err)
	}
	s.audit(r, "ztp.save", nil, map[string]any{"serial_number": in.Serial, "ssid": p.SSID, "login": p.PPPoE}, "success", "")
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func checkProvision(serial string, p store.Provision) string {
	if !serialRe.MatchString(serial) {
		return "Serial inválido: copie como está na etiqueta (de 4 a 64 letras e números)."
	}
	if p.SSID == "" && p.PPPoE == "" {
		return "Preencha o Wi-Fi, o PPPoE ou os dois."
	}
	if p.SSID == "" && (p.WiFiPass != "" || p.SSID5 != "" || p.Pass5 != "") {
		return "Informe o nome da rede Wi-Fi."
	}
	if p.SSID != "" && p.WiFiPass == "" {
		return "Informe a senha do Wi-Fi."
	}
	for _, c := range p.WiFi() {
		if err := c.Check(); err != nil {
			return err.Error()
		}
	}
	if p.PPPoE != "" {
		if err := p.Login().Check(); err != nil {
			return err.Error()
		}
		if p.PPPPass == "" {
			return "Informe a senha do PPPoE."
		}
	} else if p.PPPPass != "" || p.VLAN != 0 {
		return "Informe o login PPPoE."
	}
	return ""
}

func (s *Server) deleteProvision(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "pid"), 10, 64)
	var serial string
	if err := s.St.DB.QueryRow(r.Context(), `DELETE FROM provisions WHERE id=$1 RETURNING serial`, id).Scan(&serial); err != nil {
		if !isNoRows(err) {
			must(err)
		}
		fail(w, 404, "not_found", "Este cadastro não existe mais.")
		return
	}
	s.audit(r, "ztp.delete", nil, map[string]string{"serial_number": serial}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// applyProvision grava agora numa CPE que já está no painel, sem esperar um reset.
func (s *Server) applyProvision(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "pid"), 10, 64)
	ctx := r.Context()
	var cpe, serial string
	if err := s.St.DB.QueryRow(ctx, `SELECT c.id::text, c.serial_number FROM provisions p JOIN cpes c ON upper(c.serial_number)=upper(p.serial)
		WHERE p.id=$1 ORDER BY c.last_inform_at DESC NULLS LAST LIMIT 1`, id).Scan(&cpe, &serial); err != nil {
		if !isNoRows(err) {
			must(err)
		}
		fail(w, 409, "not_here", "Esta CPE ainda não chegou ao servidor. O cadastro é aplicado sozinho quando ela chegar.")
		return
	}
	var blocked bool
	must(s.St.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cpe_blocks WHERE serial=upper($1))`, serial).Scan(&blocked))
	if blocked {
		fail(w, 409, "blocked", msgBlocked)
		return
	}
	n, err := s.St.QueueProvision(ctx, cpe, serial, userOf(r).Name, false)
	must(err)
	if n == 0 {
		fail(w, 409, "already_queued", "Já existe uma configuração esperando esta CPE.")
		return
	}
	s.audit(r, "ztp.apply", &cpe, nil, "success", "")
	resp := s.callCPE(ctx, cpe)
	resp["cpe_id"] = cpe
	writeJSON(w, http.StatusAccepted, resp)
}
