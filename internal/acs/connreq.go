package acs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/Kallebe-Assis/ServerACS/internal/cwmp"
)

// ErrConnReqTarget: o endereço de Connection Request não está nas redes de CPE (proteção contra usar o ACS para
// acessar outros endereços).
var ErrConnReqTarget = errors.New("endereço de Connection Request fora das redes de CPE")

var crClient = &http.Client{
	Timeout: 8 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
	Transport: &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, DisableKeepAlives: true},
}

// ConnectionRequest pede à CPE que abra uma sessão agora (TR-069 §3.2.2): GET no ConnectionRequestURL com as
// credenciais que o ACS gravou nela (Digest; Basic se a CPE só oferecer Basic).
func ConnectionRequest(ctx context.Context, rawURL, user, pass string, networks []netip.Prefix) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("ConnectionRequestURL inválida")
	}
	a, err := netip.ParseAddr(strings.Trim(u.Hostname(), "[]"))
	if err != nil {
		return ErrConnReqTarget
	}
	a = a.Unmap()
	ok := false
	for _, p := range networks {
		if p.Contains(a) {
			ok = true
			break
		}
	}
	if !ok {
		return ErrConnReqTarget
	}
	do := func(auth string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		return crClient.Do(req)
	}
	res, err := do("")
	if err != nil {
		return fmt.Errorf("CPE não respondeu ao Connection Request: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	res.Body.Close()
	if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusNoContent {
		return nil
	}
	if res.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("CPE respondeu %d ao Connection Request", res.StatusCode)
	}
	var auth string
	for _, ch := range res.Header.Values("WWW-Authenticate") {
		if strings.HasPrefix(ch, "Digest ") {
			auth = cwmp.DigestAuthorization(ch, http.MethodGet, u.RequestURI(), user, pass)
			break
		}
	}
	if auth == "" {
		req, _ := http.NewRequest(http.MethodGet, u.String(), nil)
		req.SetBasicAuth(user, pass)
		auth = req.Header.Get("Authorization")
	}
	res, err = do(auth)
	if err != nil {
		return fmt.Errorf("CPE não respondeu ao Connection Request: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusNoContent:
		return nil
	case http.StatusUnauthorized:
		return errors.New("a CPE recusou as credenciais de Connection Request")
	}
	return fmt.Errorf("CPE respondeu %d ao Connection Request", res.StatusCode)
}
