// Package secret cifra valores guardados no banco (senhas de Connection Request das CPEs, segredo TOTP, senha das
// credenciais ACS) com AES-256-GCM. A chave vem de QACS_DATA_KEY (gerada pelo instalador, fica só no .env).
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

// Box cifra e decifra com a chave derivada de QACS_DATA_KEY.
type Box struct{ aead cipher.AEAD }

// New deriva a chave AES-256 (sha256 da QACS_DATA_KEY).
func New(dataKey string) (*Box, error) {
	if len(dataKey) < 32 {
		return nil, errors.New("QACS_DATA_KEY curta")
	}
	k := sha256.Sum256([]byte("quasaracs-data-v1\x00" + dataKey))
	b, err := aes.NewCipher(k[:])
	if err != nil {
		return nil, err
	}
	a, err := cipher.NewGCM(b)
	if err != nil {
		return nil, err
	}
	return &Box{aead: a}, nil
}

// Seal devolve nonce||texto cifrado.
func (b *Box) Seal(plain []byte) []byte {
	n := make([]byte, b.aead.NonceSize())
	_, _ = rand.Read(n)
	return b.aead.Seal(n, n, plain, nil)
}

// Open decifra o que Seal produziu.
func (b *Box) Open(sealed []byte) ([]byte, error) {
	ns := b.aead.NonceSize()
	if len(sealed) < ns {
		return nil, errors.New("valor cifrado inválido")
	}
	return b.aead.Open(nil, sealed[:ns], sealed[ns:], nil)
}

// SealString / OpenString: atalhos para texto.
func (b *Box) SealString(s string) []byte { return b.Seal([]byte(s)) }

func (b *Box) OpenString(sealed []byte) (string, error) {
	p, err := b.Open(sealed)
	return string(p), err
}

const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// RandomString gera n caracteres sem ambíguos (senhas de Connection Request e credenciais ACS).
func RandomString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
