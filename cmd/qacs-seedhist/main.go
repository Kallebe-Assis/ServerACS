// qacs-seedhist: enche o banco com histórico sintético (cpe_metrics) para medir tamanho e tempo das consultas com
// 30 dias de dados (roteiro §19, etapa 6). NÃO use em produção: cria CPEs falsas (serial SEED…) se faltarem.
//
//	qacs-seedhist -db postgres://… -n 50000 -days 30 -interval 900
//	    50 mil CPEs × 30 dias × 96 leituras/dia (900 s) ≈ 144 milhões de linhas
//	qacs-seedhist -db … -bench-only      só mede as consultas e o tamanho
package main

import (
	"context"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"sort"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	flDB       = flag.String("db", os.Getenv("QACS_DATABASE_URL"), "URL do PostgreSQL")
	flN        = flag.Int("n", 5000, "CPEs")
	flDays     = flag.Int("days", 30, "dias de histórico")
	flInterval = flag.Int("interval", 900, "segundos entre leituras")
	flBench    = flag.Bool("bench-only", false, "só medir")
	flWorkers  = flag.Int("workers", 4, "dias gravados em paralelo")
)

func main() {
	flag.Parse()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *flDB)
	if err != nil {
		fail(err)
	}
	defer pool.Close()
	if !*flBench {
		ids := ensureCPEs(ctx, pool, *flN)
		seed(ctx, pool, ids)
	}
	bench(ctx, pool)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "erro:", err)
	os.Exit(1)
}

func ensureCPEs(ctx context.Context, pool *pgxpool.Pool, n int) []string {
	var have int
	_ = pool.QueryRow(ctx, `SELECT count(*) FROM cpes`).Scan(&have)
	if have < n {
		t0 := time.Now()
		_, err := pool.Exec(ctx, `INSERT INTO cpes(serial_number, oui, manufacturer, product_class, pppoe_username, pppoe_base, rx_power, status, last_inform_at)
			SELECT 'SEED' || lpad(g::text, 8, '0'), '5EED00', 'SEED', 'SEED-ONU', 'seed' || g || '@provedor', 'seed' || g,
				-15 - random()*10, 'online', now() - random() * interval '15 minutes'
			FROM generate_series(1, $1) g ON CONFLICT DO NOTHING`, n-have)
		if err != nil {
			fail(err)
		}
		fmt.Printf("CPEs criadas: %d em %s\n", n-have, time.Since(t0).Round(time.Millisecond))
	}
	rows, err := pool.Query(ctx, `SELECT id::text FROM cpes ORDER BY id LIMIT $1`, n)
	if err != nil {
		fail(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		fail(err)
	}
	return ids
}

func seed(ctx context.Context, pool *pgxpool.Pool, ids []string) {
	per := 86400 / *flInterval
	total := int64(len(ids)) * int64(per) * int64(*flDays)
	fmt.Printf("Gerando %d linhas (%d CPEs × %d dias × %d leituras/dia)…\n", total, len(ids), *flDays, per)
	t0 := time.Now()
	today := time.Now().UTC().Truncate(24 * time.Hour)
	days := make(chan int)
	errc := make(chan error, *flWorkers)
	var done atomic.Int64
	for w := 0; w < *flWorkers; w++ {
		go func() {
			for d := range days {
				day := today.AddDate(0, 0, -d)
				name := "cpe_metrics_" + day.Format("20060102")
				if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF cpe_metrics FOR VALUES FROM ('%s') TO ('%s')`,
					name, day.Format("2006-01-02"), day.AddDate(0, 0, 1).Format("2006-01-02"))); err != nil {
					errc <- err
					return
				}
				src := &dayRows{ids: ids, day: day, per: per, step: time.Duration(*flInterval) * time.Second, now: time.Now()}
				n, err := pool.CopyFrom(ctx, pgx.Identifier{name},
					[]string{"cpe_id", "ts", "rx_power", "tx_power", "temperature", "uptime_s", "pppoe_up", "wifi_clients_24", "wifi_clients_5",
						"hosts_total", "cpu_pct", "mem_pct", "wan_rx_bytes", "wan_tx_bytes"}, src)
				if err != nil {
					errc <- err
					return
				}
				// índice depois da carga (como a função de partições cria)
				if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE INDEX IF NOT EXISTS %s_idx ON %s (cpe_id, ts)`, name, name)); err != nil {
					errc <- err
					return
				}
				done.Add(n)
				fmt.Printf("  %s: %d linhas (%.0f s desde o início)\n", name, n, time.Since(t0).Seconds())
			}
			errc <- nil
		}()
	}
	for d := 0; d < *flDays; d++ {
		days <- d
	}
	close(days)
	for w := 0; w < *flWorkers; w++ {
		if err := <-errc; err != nil {
			fail(err)
		}
	}
	_, _ = pool.Exec(ctx, `ANALYZE cpe_metrics`)
	fmt.Printf("Carga: %d linhas em %s (%.0f linhas/s)\n", done.Load(), time.Since(t0).Round(time.Second), float64(done.Load())/time.Since(t0).Seconds())
}

// dayRows gera as linhas de um dia sem guardar tudo na memória.
type dayRows struct {
	ids      []string
	day, now time.Time
	per      int
	step     time.Duration
	i, k     int
	r        *rand.Rand
	cur      []any
	base     float64
	started  bool
}

func (d *dayRows) Next() bool {
	for {
		if !d.started {
			d.started = true
		} else {
			d.k++
		}
		if d.k >= d.per {
			d.k = 0
			d.i++
		}
		if d.i >= len(d.ids) {
			return false
		}
		if d.k == 0 {
			d.r = rand.New(rand.NewPCG(uint64(d.i), uint64(d.day.Unix())))
			d.base = -14 - d.r.Float64()*11
		}
		ts := d.day.Add(time.Duration(d.k)*d.step + time.Duration(d.i%int(d.step.Seconds()))*time.Second)
		if ts.After(d.now) {
			continue
		}
		up := int64(ts.Sub(d.day).Seconds()) + int64(d.i*977%864000)
		rx := float32(d.base + d.r.Float64()*0.6 - 0.3)
		d.cur = []any{d.ids[d.i], ts, rx, float32(2 + d.r.Float64()*0.4), float32(40 + d.r.Float64()*15), up, true,
			int16(d.r.IntN(8)), int16(d.r.IntN(6)), int16(d.r.IntN(15)), float32(d.r.Float64() * 40), float32(30 + d.r.Float64()*40),
			up * 9000, up * 1500}
		return true
	}
}
func (d *dayRows) Values() ([]any, error) { return d.cur, nil }
func (d *dayRows) Err() error             { return nil }

func bench(ctx context.Context, pool *pgxpool.Pool) {
	var rows int64
	var size string
	_ = pool.QueryRow(ctx, `SELECT COALESCE(sum(c.reltuples),0)::bigint, pg_size_pretty(COALESCE(sum(pg_total_relation_size(c.oid)),0))
		FROM pg_inherits i JOIN pg_class c ON c.oid=i.inhrelid JOIN pg_class p ON p.oid=i.inhparent WHERE p.relname='cpe_metrics'`).Scan(&rows, &size)
	var dbSize string
	_ = pool.QueryRow(ctx, `SELECT pg_size_pretty(pg_database_size(current_database()))`).Scan(&dbSize)
	fmt.Printf("\ncpe_metrics: ~%d linhas, %s (banco inteiro: %s)\n", rows, size, dbSize)
	ids := func(n int) []string {
		r, _ := pool.Query(ctx, `SELECT id::text FROM cpes ORDER BY random() LIMIT $1`, n)
		out, _ := pgx.CollectRows(r, pgx.RowTo[string])
		return out
	}(30)
	measure := func(label string, fn func(id string) error) {
		var lat []time.Duration
		for _, id := range ids {
			t := time.Now()
			if err := fn(id); err != nil {
				fmt.Printf("  %-38s erro: %v\n", label, err)
				return
			}
			lat = append(lat, time.Since(t))
		}
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		fmt.Printf("  %-38s p50 %-8s p95 %-8s máx %s\n", label, lat[len(lat)/2].Round(time.Millisecond), lat[len(lat)*95/100].Round(time.Millisecond), lat[len(lat)-1].Round(time.Millisecond))
	}
	hist := func(hours int) func(string) error {
		return func(id string) error {
			r, err := pool.Query(ctx, `SELECT ts, rx_power, tx_power, temperature, uptime_s, pppoe_up, wifi_clients_24, wifi_clients_5,
				hosts_total, cpu_pct, mem_pct, wan_rx_bytes, wan_tx_bytes FROM cpe_metrics WHERE cpe_id=$1 AND ts > now() - make_interval(hours => $2) ORDER BY ts LIMIT 20000`, id, hours)
			if err != nil {
				return err
			}
			for r.Next() {
			}
			r.Close()
			return r.Err()
		}
	}
	fmt.Println("Consultas (30 CPEs sorteadas):")
	measure("histórico da CPE, 24 h", hist(24))
	measure("histórico da CPE, 7 dias", hist(24*7))
	measure("histórico da CPE, 30 dias", hist(24*30))
	measure("degradação de sinal (alerta, 1 CPE)", func(id string) error {
		var v *float64
		return pool.QueryRow(ctx, `SELECT avg(rx_power) FROM cpe_metrics WHERE cpe_id=$1 AND ts > now() - interval '24 hours'`, id).Scan(&v)
	})
	t := time.Now()
	var n int64
	err := pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT cpe_id FROM cpe_metrics WHERE ts > now() - interval '24 hours'
		GROUP BY cpe_id HAVING max(rx_power) - min(rx_power) > 3) x`).Scan(&n)
	fmt.Printf("  %-38s %s (%d CPEs, %v)\n", "varredura de degradação (todas, 24 h)", time.Since(t).Round(time.Millisecond), n, err)
	t = time.Now()
	_, err = pool.Exec(ctx, `SELECT qacs_metrics_partitions(30)`)
	fmt.Printf("  %-38s %s (%v)\n", "manutenção de partições", time.Since(t).Round(time.Millisecond), err)
}
