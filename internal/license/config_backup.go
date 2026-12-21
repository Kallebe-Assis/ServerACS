package license

// Envio do backup de configuração para a Central NQ (mesmo protocolo do NetQuasar, docs/PROTOCOLO.md da Central,
// «Backup das configurações»):
//
//	POST /agent/v1/config-backup   (cabeçalhos X-NQ-* assinados com a chave de licença, como o check-in)
//	{"project":"QuasarACS","install_id","version","reason","exported_at","sha256","enc":"aes-256-gcm+gzip","data"}
//
// data = base64(nonce ‖ AES-256-GCM(gzip(JSON))), chave HMAC-SHA256(chave de licença, "netquasar-config-backup-v1"),
// AAD "nq-config-backup|<install_id>". A Central decifra, confere (_schema.kind = "quasaracs_configuration") e
// guarda cifrado com a chave dela. O backup anterior só é substituído quando este é aceito.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	configBackupPath = "/agent/v1/config-backup"
	configBackupInfo = "netquasar-config-backup-v1"
)

// ConfigBackupKey deriva a chave de cifra do backup (igual na Central e no NetQuasar).
func ConfigBackupKey(licenseKey string) []byte {
	mac := hmac.New(sha256.New, []byte(licenseKey))
	mac.Write([]byte(configBackupInfo))
	return mac.Sum(nil)
}

// SealConfigBackup compacta e cifra o JSON do backup.
func SealConfigBackup(licenseKey, installID string, raw []byte) ([]byte, error) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(ConfigBackupKey(licenseKey))
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, gz.Bytes(), []byte("nq-config-backup|"+installID)), nil
}

// UploadConfigBackup envia o backup (JSON) para a Central. reason: daily | requested | manual.
func (m *Manager) UploadConfigBackup(ctx context.Context, raw []byte, reason string, exportedAt time.Time) error {
	if !m.Ready() {
		if m != nil && m.fatal != "" {
			return errors.New(m.fatal)
		}
		return errors.New("licença da Central NQ desligada: sem chave de licença, não há para onde enviar o backup")
	}
	installID := m.installID()
	sealed, err := SealConfigBackup(m.key, installID, raw)
	if err != nil {
		return fmt.Errorf("cifrar o backup: %w", err)
	}
	sum := sha256.Sum256(raw)
	body, _ := json.Marshal(map[string]string{
		"project":     Project,
		"install_id":  installID,
		"version":     m.version,
		"reason":      reason,
		"exported_at": exportedAt.UTC().Format(time.RFC3339),
		"sha256":      hex.EncodeToString(sum[:]),
		"enc":         "aes-256-gcm+gzip",
		"data":        base64.StdEncoding.EncodeToString(sealed),
	})
	nb := make([]byte, 16)
	_, _ = rand.Read(nb)
	nonce := hex.EncodeToString(nb)
	ts := fmt.Sprint(time.Now().Unix())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url+configBackupPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-NQ-Key-Id", m.keyID)
	req.Header.Set("X-NQ-Timestamp", ts)
	req.Header.Set("X-NQ-Nonce", nonce)
	req.Header.Set("X-NQ-Signature", RequestSignature(m.key, http.MethodPost, configBackupPath, ts, nonce, body))
	cl := &http.Client{Timeout: 2 * time.Minute}
	res, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("Central NQ inacessível: %w", err)
	}
	defer res.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.Unmarshal(rb, &e)
		if e.Error == "" {
			e.Error = http.StatusText(res.StatusCode)
		}
		return fmt.Errorf("Central recusou o backup (%d): %s", res.StatusCode, e.Error)
	}
	return nil
}
