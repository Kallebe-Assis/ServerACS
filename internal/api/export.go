package api

import (
	"encoding/csv"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// csvCell: o que vem da CPE é texto de terceiros; começo com = + - @ viraria fórmula na planilha.
func csvCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// exportCPEs: GET /cpes/export — a lista com a busca, o filtro e a ordem da tela, em CSV para planilha.
func (s *Server) exportCPEs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cond, args := cpeFilter(strings.TrimSpace(q.Get("q")), q.Get("status"), userOf(r).ID)
	rows, err := s.St.DB.Query(r.Context(), `SELECT c.serial_number, c.manufacturer, c.product_class, c.software_version, c.status, c.pppoe_username,
			COALESCE(sb.name,''), COALESCE(sb.code,''), c.rx_power, c.tx_power, c.temperature, COALESCE(host(c.cgnat_ip),''), COALESCE(host(c.remote_ip),''), c.mac_wan, c.last_inform_at, c.notes
		FROM cpes c LEFT JOIN subscribers sb ON sb.id=c.subscriber_id WHERE `+cond+` ORDER BY `+cpeOrder(q.Get("sort"), q.Get("dir")), args...)
	if err != nil {
		logErr("exportCPEs", err)
		fail(w, http.StatusServiceUnavailable, "db", msgDBDown)
		return
	}
	defer rows.Close()
	s.audit(r, "cpe.export", nil, map[string]string{"q": q.Get("q"), "status": q.Get("status")}, "success", "")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="cpes-`+time.Now().Format("2006-01-02")+`.csv"`)
	_, _ = w.Write([]byte("\xef\xbb\xbf")) // acentos certos no Excel
	c := csv.NewWriter(w)
	c.Comma = ';'
	_ = c.Write([]string{"Serial", "Fabricante", "Modelo", "Firmware", "Situação", "Login PPPoE", "Assinante", "Código", "Sinal RX (dBm)", "Sinal TX (dBm)", "Temperatura (°C)", "IP WAN", "IP do informe", "MAC WAN", "Último informe", "Anotações"})
	num := func(v *float32) string {
		if v == nil {
			return ""
		}
		return strings.Replace(strconv.FormatFloat(float64(*v), 'f', 2, 32), ".", ",", 1)
	}
	st := map[string]string{"online": "Online", "offline": "Offline", "critical_signal": "Sinal crítico"}
	for rows.Next() {
		var serial, man, model, sw, status, login, name, code, wan, ip, mac, notes string
		var rx, tx, temp *float32
		var last *time.Time
		if err := rows.Scan(&serial, &man, &model, &sw, &status, &login, &name, &code, &rx, &tx, &temp, &wan, &ip, &mac, &last, &notes); err != nil {
			log.Printf("api: exportCPEs: %v", err)
			continue
		}
		when := ""
		if last != nil {
			when = last.Local().Format("02/01/2006 15:04:05")
		}
		_ = c.Write([]string{csvCell(serial), csvCell(man), csvCell(model), csvCell(sw), st[status], csvCell(login), csvCell(name), csvCell(code), num(rx), num(tx), num(temp), wan, ip, csvCell(mac), when, csvCell(notes)})
	}
	c.Flush()
	if err := rows.Err(); err != nil {
		log.Printf("api: exportCPEs: %v", err)
		panic(http.ErrAbortHandler) // corta a transferência: um arquivo pela metade não pode parecer completo
	}
}

// setNotes: PUT /cpes/{id}/notes {"notes"}
func (s *Server) setNotes(w http.ResponseWriter, r *http.Request) {
	id, ok := cpeID(w, r)
	if !ok {
		return
	}
	var in struct {
		Notes string `json:"notes"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	in.Notes = strings.TrimSpace(in.Notes)
	if len([]rune(in.Notes)) > 2000 {
		fail(w, 400, "bad_request", "As anotações podem ter até 2000 letras.")
		return
	}
	if mustExec(s.St.DB.Exec(r.Context(), `UPDATE cpes SET notes=$2 WHERE id=$1`, id, in.Notes)).RowsAffected() == 0 {
		fail(w, 404, "not_found", "CPE não encontrada.")
		return
	}
	s.audit(r, "cpe.notes", &id, map[string]string{"notes": truncateRunes(in.Notes, 200)}, "success", "")
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
