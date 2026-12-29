package api

// Tela Configurações → Backup: backup de configuração (Central NQ e arquivo) e backup do banco para S3.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/buildinfo"
	"github.com/Kallebe-Assis/ServerACS/internal/cfgbackup"
	"github.com/Kallebe-Assis/ServerACS/internal/dbbackup"
	"github.com/Kallebe-Assis/ServerACS/internal/store"
)

func (s *Server) getBackup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := map[string]any{
		"s3":       dbbackup.Load(ctx, s.St),
		"s3_last":  dbbackup.LastResult(ctx, s.St),
		"central":  s.Lic.Ready(),
		"config":   cfgbackup.State{},
		"local_db": "Backup diário do banco no servidor: /opt/quasaracs/backups (comando quasaracs backup; guarda os 7 últimos diários).",
	}
	if s.Backup != nil {
		out["config"] = s.Backup.State()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) putBackupS3(w http.ResponseWriter, r *http.Request) {
	var in struct {
		dbbackup.Settings
		Secret *string `json:"secret"`
	}
	if err := decode(r, &in); err != nil {
		fail(w, 400, "bad_request", err.Error())
		return
	}
	ctx := r.Context()
	in.Endpoint = strings.TrimRight(strings.TrimSpace(in.Endpoint), "/")
	in.Bucket = strings.TrimSpace(in.Bucket)
	in.Prefix = strings.TrimLeft(strings.TrimSpace(in.Prefix), "/")
	if in.Prefix != "" && !strings.HasSuffix(in.Prefix, "/") {
		in.Prefix += "/"
	}
	if in.KeepDays < 1 || in.KeepDays > 365 {
		fail(w, 400, "bad_request", "Guardar no S3 por 1 a 365 dias.")
		return
	}
	if in.Enabled && (in.Endpoint == "" || in.Bucket == "" || in.AccessKey == "") {
		fail(w, 400, "bad_request", "Para ligar o envio, preencha endereço, bucket e chave de acesso.")
		return
	}
	if in.Endpoint != "" && !strings.HasPrefix(in.Endpoint, "https://") && !strings.HasPrefix(in.Endpoint, "http://") {
		fail(w, 400, "bad_request", "O endereço do S3 começa com https://.")
		return
	}
	b := map[bool]string{true: "1", false: "0"}
	for k, v := range map[string]string{
		store.KeyS3Enabled: b[in.Enabled], store.KeyS3Endpoint: in.Endpoint, store.KeyS3Region: strings.TrimSpace(in.Region),
		store.KeyS3Bucket: in.Bucket, store.KeyS3Prefix: in.Prefix, store.KeyS3AccessKey: strings.TrimSpace(in.AccessKey),
		store.KeyS3KeepDays: strconv.Itoa(in.KeepDays), store.KeyBackupNoMetric: b[in.SkipMetrics],
	} {
		must(s.St.Set(ctx, k, v))
	}
	if in.Secret != nil && *in.Secret != "" {
		must(s.St.SetSecret(ctx, store.KeyS3Secret, strings.TrimSpace(*in.Secret)))
	}
	if in.Enabled && s.St.GetSecret(ctx, store.KeyS3Secret) == "" {
		must(s.St.Set(ctx, store.KeyS3Enabled, "0"))
		fail(w, 400, "bad_request", "Informe o segredo da chave de acesso.")
		return
	}
	safe := in.Settings
	safe.HasSecret = in.Secret != nil && *in.Secret != ""
	s.audit(r, "settings.backup_s3", nil, safe, "success", "")
	s.getBackup(w, r)
}

func (s *Server) testBackupS3(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	set := dbbackup.Load(ctx, s.St)
	c := dbbackup.Client(ctx, s.St, set)
	if err := c.Test(ctx, set.Prefix); err != nil {
		fail(w, 400, "s3", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) listBackupS3(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	set := dbbackup.Load(ctx, s.St)
	objs, err := dbbackup.Client(ctx, s.St, set).List(ctx, set.Prefix)
	if err != nil {
		fail(w, 400, "s3", err.Error())
		return
	}
	if len(objs) > 200 {
		objs = objs[:200]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": objs})
}

func (s *Server) sendConfigBackup(w http.ResponseWriter, r *http.Request) {
	if s.Backup == nil || !s.Lic.Ready() {
		fail(w, 400, "no_central", "Sem licença da Central NQ configurada: não há para onde enviar. Use «Baixar arquivo».")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	err := s.Backup.Send(ctx, "manual")
	st := "success"
	if err != nil {
		st = "error"
	}
	s.audit(r, "backup.config_send", nil, nil, st, errString(err))
	if err != nil {
		fail(w, 502, "central", err.Error())
		return
	}
	cctx, ccancel := context.WithTimeout(r.Context(), 20*time.Second)
	s.Lic.CheckNow(cctx) // a Central vê o envio novo já no check-in
	ccancel()
	writeJSON(w, http.StatusOK, s.Backup.State())
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *Server) exportConfigBackup(w http.ResponseWriter, r *http.Request) {
	raw, at, err := cfgbackup.Export(r.Context(), s.St, buildinfo.Version)
	if err != nil {
		logErr("exportConfigBackup", err)
		fail(w, 500, "db", "Não consegui gerar o backup.")
		return
	}
	s.audit(r, "backup.config_export", nil, nil, "success", "")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="quasaracs-config-`+at.Format("20060102-150405")+`.json"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(raw)
}

func (s *Server) importConfigBackup(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 32<<20+1))
	if err != nil || len(raw) > 32<<20 {
		fail(w, 400, "bad_request", "Arquivo grande demais (máximo 32 MB).")
		return
	}
	q := r.URL.Query()
	opt := cfgbackup.ImportOptions{Secrets: q.Get("secrets") == "1", Users: q.Get("users") == "1"}
	res, err := cfgbackup.Import(r.Context(), s.St, raw, opt)
	if err != nil {
		s.audit(r, "backup.config_import", nil, opt, "error", err.Error())
		fail(w, 400, "bad_backup", err.Error())
		return
	}
	_ = s.St.LoadDrivers(r.Context(), s.Drivers)
	s.St.LoadNetworks(r.Context(), s.Cfg)
	s.forgetPanelNets()
	if opt.Secrets && s.OnACSChange != nil {
		s.OnACSChange()
	}
	summary, _ := json.Marshal(res)
	s.audit(r, "backup.config_import", nil, opt, "success", string(summary))
	writeJSON(w, http.StatusOK, res)
}
