package api

import (
	"context"
	"net/http"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/queue"
)

// adoption: GET /adoption — quem está chegando: as últimas CPEs novas e as chamadas que a porta CWMP recusou nas
// últimas 24 h, com o motivo. Some da lista o endereço que depois conseguiu informar.
func (s *Server) adoption(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	type arrival struct {
		ID           string     `json:"id"`
		Serial       string     `json:"serial_number"`
		Manufacturer string     `json:"manufacturer"`
		ProductClass string     `json:"product_class"`
		RemoteIP     *string    `json:"remote_ip"`
		FirstSeen    time.Time  `json:"first_seen_at"`
		LastInform   *time.Time `json:"last_inform_at"`
	}
	recent := []arrival{}
	rows, err := s.St.DB.Query(ctx, `SELECT id::text, serial_number, manufacturer, product_class, host(remote_ip), first_seen_at, last_inform_at
		FROM cpes ORDER BY first_seen_at DESC LIMIT 8`)
	if err != nil {
		logErr("adoption", err)
		fail(w, 500, "db", "Erro ao consultar.")
		return
	}
	for rows.Next() {
		var a arrival
		if rows.Scan(&a.ID, &a.Serial, &a.Manufacturer, &a.ProductClass, &a.RemoteIP, &a.FirstSeen, &a.LastInform) == nil {
			recent = append(recent, a)
		}
	}
	rows.Close()
	must(rows.Err())
	refused := []queue.Refused{}
	if s.Q != nil {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		xs := s.Q.ListRefused(rctx)
		cancel()
		for _, x := range xs {
			var ok bool
			_ = s.St.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cpes WHERE remote_ip = $1::inet AND last_inform_at > $2)`, x.IP, x.At).Scan(&ok)
			if !ok {
				refused = append(refused, x)
			}
			if len(refused) == 20 {
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"recent": recent, "refused": refused})
}
