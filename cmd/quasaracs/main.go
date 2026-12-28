// Comando quasaracs: um binário só, com três papéis (QACS_ROLE=cwmp|api|worker, ou all).
//
//	quasaracs                     sobe o papel de QACS_ROLE (padrão: serve)
//	quasaracs migrate             aplica as migrações e sai
//	quasaracs reset-password EMAIL   gera uma senha nova para o usuário (mostra uma vez)
//	quasaracs healthcheck         usado pelo Docker (HEALTHCHECK) e pelo instalador
//	quasaracs backup-upload NOME   envia para o S3 o backup lido da entrada (o comando quasaracs do servidor chama)
//	quasaracs backup-pgdump-args  argumentos extras do pg_dump (sem histórico de métricas, se configurado)
//	quasaracs version
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/acs"
	"github.com/Kallebe-Assis/ServerACS/internal/api"
	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
	"github.com/Kallebe-Assis/ServerACS/internal/cfgbackup"
	"github.com/Kallebe-Assis/ServerACS/internal/config"
	"github.com/Kallebe-Assis/ServerACS/internal/db"
	"github.com/Kallebe-Assis/ServerACS/internal/dbbackup"
	"github.com/Kallebe-Assis/ServerACS/internal/drivers"
	"github.com/Kallebe-Assis/ServerACS/internal/license"
	"github.com/Kallebe-Assis/ServerACS/internal/queue"
	"github.com/Kallebe-Assis/ServerACS/internal/secret"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
	"github.com/Kallebe-Assis/ServerACS/internal/update"
	"github.com/Kallebe-Assis/ServerACS/internal/worker"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "version", "--version", "-v":
		fmt.Printf("QuasarACS %s %s %s\n", buildinfo.Version, buildinfo.Commit, buildinfo.BuildDate)
		return
	case "fetch-release":
		err = fetchRelease(os.Args[2:])
	case "healthcheck":
		err = healthcheck()
	case "migrate":
		err = migrateOnly()
	case "reset-password":
		if len(os.Args) < 3 {
			err = errors.New("uso: quasaracs reset-password EMAIL")
		} else {
			err = resetPassword(os.Args[2])
		}
	case "backup-upload":
		if len(os.Args) < 3 {
			err = errors.New("uso: quasaracs backup-upload NOME < arquivo")
		} else {
			err = backupUpload(os.Args[2])
		}
	case "backup-pgdump-args":
		err = backupPgDumpArgs()
	case "serve":
		err = serve()
	default:
		err = fmt.Errorf("comando desconhecido %q (use serve, migrate, reset-password, backup-upload, backup-pgdump-args, fetch-release, healthcheck, version)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err)
		os.Exit(1)
	}
}

func healthcheck() error {
	role := strings.ToLower(os.Getenv("QACS_ROLE"))
	url := ""
	switch role {
	case "cwmp":
		url = "http://127.0.0.1" + port(os.Getenv("QACS_CWMP_ADDR"), ":7547") + "/health"
	case "worker":
		return nil // o worker não abre porta; o Docker o reinicia se o processo cair
	default:
		url = "http://127.0.0.1" + port(os.Getenv("QACS_PANEL_ADDR"), ":8090") + "/api/health"
	}
	c := &http.Client{Timeout: 4 * time.Second}
	res, err := c.Get(url)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("saúde respondeu %d", res.StatusCode)
	}
	return nil
}

func port(addr, def string) string {
	if addr == "" {
		addr = def
	}
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i:]
	}
	return def
}

func openStore(ctx context.Context, cfg *config.Config, conns int32) (*store.Store, error) {
	pool, err := db.Connect(ctx, cfg.DatabaseURL, conns)
	if err != nil {
		return nil, err
	}
	box, err := secret.New(cfg.DataKey)
	if err != nil {
		return nil, err
	}
	return &store.Store{DB: pool, Box: box}, nil
}

func migrateOnly() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := openStore(ctx, cfg, 2)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	return db.Migrate(ctx, st.DB)
}

func resetPassword(email string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := openStore(ctx, cfg, 2)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	pass := secret.RandomString(14)
	hash, err := api.HashPassword(pass)
	if err != nil {
		return err
	}
	tag, err := st.DB.Exec(ctx, `UPDATE users SET password_hash=$2, active=true, updated_at=now() WHERE lower(email)=lower($1)`, email, hash)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("usuário %s não existe", email)
	}
	_, _ = st.DB.Exec(ctx, `DELETE FROM sessions WHERE user_id=(SELECT id FROM users WHERE lower(email)=lower($1))`, email)
	st.Audit(ctx, "system", "linha de comando", "", "user.password_reset_cli", nil, map[string]string{"email": email}, "success", "")
	fmt.Printf("Nova senha de %s: %s\n(troque em Minha conta depois de entrar)\n", email, pass)
	return nil
}

func serve() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log.SetPrefix("[" + cfg.Role + "] ")
	log.Printf("QuasarACS %s (%s) iniciando", buildinfo.Version, cfg.Role)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	conns := int32(8)
	if cfg.Role == "worker" || cfg.Role == "all" {
		conns = int32(cfg.Workers*2 + 4)
	}
	st, err := openStore(ctx, cfg, conns)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	if err := db.Migrate(ctx, st.DB); err != nil {
		return err
	}
	q, err := queue.Open(ctx, cfg.RedisURL)
	if err != nil {
		return err
	}
	reg, err := drivers.NewRegistry()
	if err != nil {
		return err
	}
	go st.WatchDrivers(ctx, reg)
	go st.WatchNetworks(ctx, cfg)

	var wg sync.WaitGroup
	var servers []*http.Server
	var cw *acs.Server
	if cfg.Runs("cwmp") {
		cw = acs.New(cfg, q, st, reg)
		servers = append(servers, &http.Server{Addr: cfg.CWMPAddr, Handler: cw.Handler(), ReadHeaderTimeout: 15 * time.Second,
			ReadTimeout: 60 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 90 * time.Second})
		if cfg.CWMPTLSAddr != "" {
			servers = append(servers, &http.Server{Addr: cfg.CWMPTLSAddr, Handler: cw.Handler(), ReadHeaderTimeout: 15 * time.Second,
				ReadTimeout: 60 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 90 * time.Second,
				TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}})
		}
	}
	if cfg.Runs("api") {
		lic := license.New(cfg.DataDir, buildinfo.Version)
		a := &api.Server{Cfg: cfg, St: st, Q: q, Lic: lic, Drivers: reg}
		if cw != nil {
			a.OnACSChange = cw.InvalidateAuth
		}
		a.Update = &update.Checker{API: cfg.GitHubAPI, Repo: cfg.UpdateRepo, Dir: update.Dir(cfg.UpdateDir),
			Token: func(ctx context.Context) string { return st.GetSecret(ctx, store.KeyUpdateToken) }}
		go a.Update.Run(ctx)
		lic.SetMetrics(a.Metrics)
		a.Backup = cfgbackup.NewRunner(st, lic, buildinfo.Version, cfg.DataDir)
		lic.SetConfigBackup(func() any { return a.Backup.State() }, a.Backup.Request)
		lic.Start(ctx)
		go a.Backup.Run(ctx)
		servers = append(servers, &http.Server{Addr: cfg.PanelAddr, Handler: a.Handler(), ReadHeaderTimeout: 15 * time.Second,
			ReadTimeout: 60 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 120 * time.Second})
	}
	if cfg.Runs("worker") {
		w := &worker.W{Q: q, St: st, Drivers: reg, N: cfg.Workers}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.Run(ctx); err != nil {
				log.Printf("worker: %v", err)
				stop()
			}
		}()
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		s := s
		go func() {
			log.Printf("escutando em %s", s.Addr)
			var err error
			if s.TLSConfig != nil {
				err = s.ListenAndServeTLS(cfg.CWMPTLSCert, cfg.CWMPTLSKey)
			} else {
				err = s.ListenAndServe()
			}
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("%s: %w", s.Addr, err)
			}
		}()
	}
	select {
	case <-ctx.Done():
	case err = <-errc:
		stop()
	}
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(sctx)
	}
	wg.Wait()
	log.Printf("encerrado")
	return err
}

// fetchRelease baixa o instalador e a imagem de uma versão. É o servidor (root) que chama, num container à parte, na
// atualização pelo painel. O token (repositório privado) vem de QACS_GITHUB_TOKEN, nunca por argumento.
func fetchRelease(args []string) error {
	if len(args) != 3 {
		return errors.New("uso: quasaracs fetch-release DONO/REPOSITORIO TAG PASTA")
	}
	c, err := update.NewClient(os.Getenv("QACS_GITHUB_API"), args[0], os.Getenv("QACS_GITHUB_TOKEN"))
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	r, err := c.Fetch(ctx, args[1], args[2])
	if err != nil {
		return err
	}
	fmt.Printf("version=%s\ncommit=%s\n", r.Version, r.Commit)
	return nil
}

func cliStore() (*store.Store, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return openStore(context.Background(), cfg, 2)
}

func backupUpload(name string) error {
	st, err := cliStore()
	if err != nil {
		return err
	}
	defer st.DB.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()
	last, err := dbbackup.Upload(ctx, st, name, os.Stdin)
	if errors.Is(err, dbbackup.ErrDisabled) {
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Println("Envio para S3 desligado (Configurações → Backup): só o backup local foi feito.")
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Printf("Enviado para o S3: %s (%d bytes); antigos apagados: %d\n", last.Key, last.Size, last.Pruned)
	return nil
}

func backupPgDumpArgs() error {
	st, err := cliStore()
	if err != nil {
		return err
	}
	defer st.DB.Close()
	fmt.Println(dbbackup.PgDumpArgs(context.Background(), st))
	return nil
}
