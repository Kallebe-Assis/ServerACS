// Package queue é a fila Redis entre a porta CWMP e os workers (roteiro §11): a porta CWMP só responde as CPEs e
// publica o que recebeu no stream qacs:in; os workers gravam no PostgreSQL. Também guarda o estado das sessões
// CWMP (vale para vários nós cwmp atrás de um balanceador) e contadores para o painel e o check-in.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	Stream    = "qacs:in"
	Group     = "workers"
	maxStream = 500000 // ~ teto do stream (aproximado); acima disso os mais velhos são descartados
)

// Tipos de mensagem do stream.
const (
	MsgInform   = "inform"
	MsgCollect  = "collect"
	MsgSettings = "settings"
)

// Q envolve o cliente Redis.
type Q struct{ R *redis.Client }

// Open conecta (tenta por até 2 minutos: o Redis pode subir depois).
func Open(ctx context.Context, url string) (*Q, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("QACS_REDIS_URL inválida: %w", err)
	}
	opt.ContextTimeoutEnabled = true // sem isto, o prazo de quem chama não vale durante a leitura
	c := redis.NewClient(opt)
	deadline := time.Now().Add(2 * time.Minute)
	for {
		pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = c.Ping(pctx).Err()
		cancel()
		if err == nil {
			return &Q{R: c}, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("não consegui conectar ao Redis: %w", err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// Publish põe uma mensagem no stream.
func (q *Q) Publish(ctx context.Context, typ string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return q.R.XAdd(ctx, &redis.XAddArgs{Stream: Stream, MaxLen: maxStream, Approx: true,
		Values: map[string]any{"t": typ, "d": b}}).Err()
}

// EnsureGroup cria o grupo de consumidores (idempotente).
func (q *Q) EnsureGroup(ctx context.Context) error {
	err := q.R.XGroupCreateMkStream(ctx, Stream, Group, "0").Err()
	if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
		return err
	}
	return nil
}

// Msg é uma mensagem lida do stream.
type Msg struct {
	ID   string
	Type string
	Data []byte
}

func conv(xs []redis.XMessage) []Msg {
	out := make([]Msg, 0, len(xs))
	for _, x := range xs {
		t, _ := x.Values["t"].(string)
		d, _ := x.Values["d"].(string)
		out = append(out, Msg{ID: x.ID, Type: t, Data: []byte(d)})
	}
	return out
}

// Read lê até count mensagens novas para o consumidor (bloqueia até block).
func (q *Q) Read(ctx context.Context, consumer string, count int64, block time.Duration) ([]Msg, error) {
	res, err := q.R.XReadGroup(ctx, &redis.XReadGroupArgs{Group: Group, Consumer: consumer, Streams: []string{Stream, ">"},
		Count: count, Block: block}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Msg
	for _, s := range res {
		out = append(out, conv(s.Messages)...)
	}
	return out, nil
}

// Reclaim pega mensagens de consumidores que morreram sem confirmar (paradas há mais de idle).
func (q *Q) Reclaim(ctx context.Context, consumer string, idle time.Duration) ([]Msg, error) {
	msgs, _, err := q.R.XAutoClaim(ctx, &redis.XAutoClaimArgs{Stream: Stream, Group: Group, Consumer: consumer,
		MinIdle: idle, Start: "0-0", Count: 200}).Result()
	if err != nil {
		return nil, err
	}
	return conv(msgs), nil
}

// Ack confirma mensagens processadas.
func (q *Q) Ack(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}
	return q.R.XAck(ctx, Stream, Group, ids...).Err()
}

// Backlog: mensagens ainda não entregues + entregues sem confirmação (fila do painel/check-in).
func (q *Q) Backlog(ctx context.Context) int64 {
	var n int64
	if gs, err := q.R.XInfoGroups(ctx, Stream).Result(); err == nil {
		for _, g := range gs {
			if g.Name == Group {
				n = g.Pending
				if g.Lag > 0 {
					n += g.Lag
				}
			}
		}
	}
	return n
}

// ---- sessões CWMP ----

func sessKey(id string) string { return "qacs:sess:" + id }

// SessionTTL: sessão sem mensagem por mais que isto é descartada (a CPE abre outra).
const SessionTTL = 2 * time.Minute

// SaveSession grava o estado (JSON) da sessão.
func (q *Q) SaveSession(ctx context.Context, id string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return q.R.Set(ctx, sessKey(id), b, SessionTTL).Err()
}

// LoadSession lê o estado; ok=false se não existe.
func (q *Q) LoadSession(ctx context.Context, id string, v any) (bool, error) {
	b, err := q.R.Get(ctx, sessKey(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

// EndSession apaga o estado.
func (q *Q) EndSession(ctx context.Context, id string) { q.R.Del(ctx, sessKey(id)) }

// ---- contadores ----

// CountInform soma um Inform no minuto atual.
func (q *Q) CountInform(ctx context.Context) {
	k := "qacs:informs:" + strconv.FormatInt(time.Now().Unix()/60, 10)
	p := q.R.TxPipeline()
	p.Incr(ctx, k)
	p.Expire(ctx, k, 3*time.Minute)
	_, _ = p.Exec(ctx)
}

// InformsPerMinute devolve os Informs do último minuto completo.
func (q *Q) InformsPerMinute(ctx context.Context) int64 {
	k := "qacs:informs:" + strconv.FormatInt(time.Now().Unix()/60-1, 10)
	n, _ := q.R.Get(ctx, k).Int64()
	return n
}

// Once devolve true para o primeiro que pedir a chave dentro do ttl (travas curtas: coleta recente, Connection
// Request em andamento).
func (q *Q) Once(ctx context.Context, key string, ttl time.Duration) bool {
	ok, err := q.R.SetNX(ctx, "qacs:once:"+key, 1, ttl).Result()
	return err == nil && ok
}

// Forget apaga uma trava de Once.
func (q *Q) Forget(ctx context.Context, key string) { q.R.Del(ctx, "qacs:once:"+key) }

// ---- chamadas recusadas (tela de Adoção) ----

const (
	refusedKey = "qacs:refused"
	refusedMax = 200            // endereços guardados
	refusedTTL = 24 * time.Hour // some da tela depois disto
)

// Refused é uma chamada que a porta CWMP não aceitou, com o motivo em palavras para quem está configurando a CPE.
type Refused struct {
	IP  string    `json:"ip"`
	Why string    `json:"why"`
	At  time.Time `json:"at"`
}

// NoteRefused guarda a última recusa de um endereço.
func (q *Q) NoteRefused(ctx context.Context, ip, why string) {
	if n, _ := q.R.HLen(ctx, refusedKey).Result(); n >= refusedMax {
		if all := q.ListRefused(ctx); len(all) >= refusedMax {
			for _, x := range all[refusedMax-1:] { // cheio: sai o mais antigo
				q.R.HDel(ctx, refusedKey, x.IP)
			}
		}
	}
	b, _ := json.Marshal(Refused{IP: ip, Why: why, At: time.Now().UTC()})
	p := q.R.TxPipeline()
	p.HSet(ctx, refusedKey, ip, b)
	p.Expire(ctx, refusedKey, refusedTTL)
	_, _ = p.Exec(ctx)
}

// ListRefused devolve as recusas das últimas 24 h, a mais nova primeiro (e apaga as vencidas).
func (q *Q) ListRefused(ctx context.Context) []Refused {
	out := []Refused{}
	all, err := q.R.HGetAll(ctx, refusedKey).Result()
	if err != nil {
		return out
	}
	for ip, v := range all {
		var x Refused
		if json.Unmarshal([]byte(v), &x) != nil || time.Since(x.At) > refusedTTL {
			q.R.HDel(ctx, refusedKey, ip)
			continue
		}
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}
