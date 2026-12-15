// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"strings"
	"time"
)

// The companion app trusts exactly one server certificate: the one whose SHA-256 fingerprint it got at
// pairing. No certificate authority is involved, so it works on a LAN and over Tailscale alike.

type pairingRecord struct {
	TokenSHA256 string `json:"token_sha256"` // the token itself is shown once and never stored
	Created     string `json:"created"`
}

func (c *Config) companionConfigurationErrors() []string {
	var errs []string
	addresses := c.PhoneAddresses()
	if len(addresses) == 0 {
		errs = append(errs, "PHONE_LISTEN must name the address the app connects to, e.g. 100.64.0.1:8443")
	}
	for _, a := range addresses {
		if host, port, err := net.SplitHostPort(a); err != nil || host == "" || port == "" {
			errs = append(errs, "PHONE_LISTEN must be host:port, e.g. 100.64.0.1:8443, or several separated by "+
				"commas (an empty host would listen everywhere)")
			break
		}
	}
	for _, f := range []string{c.PhoneCertFile, c.PhoneKeyFile, c.PairingFile} {
		if _, err := os.Stat(f); err != nil {
			errs = append(errs, "The companion app isn't paired yet: run `offping pair`")
			break
		}
	}
	return errs
}

// CertFingerprint is the base64url SHA-256 of the certificate's DER bytes: what the app pins.
func CertFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// ensureCertificate creates a self-signed ECDSA P-256 certificate (10 years) unless one exists.
func ensureCertificate(cfg *Config, hosts []string, renew bool) (fingerprint string, err error) {
	if !renew {
		if cert, err := tls.LoadX509KeyPair(cfg.PhoneCertFile, cfg.PhoneKeyFile); err == nil {
			return CertFingerprint(cert.Certificate[0]), nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return "", err
	}
	template := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "offping"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"offping"},
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else if h != "" {
			template.DNSNames = append(template.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", err
	}
	if err := writePrivate(cfg.PhoneKeyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})); err != nil {
		return "", err
	}
	if err := writePrivate(cfg.PhoneCertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); err != nil {
		return "", err
	}
	return CertFingerprint(der), nil
}

func writePrivate(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Pair makes a new app token (revoking the old one), keeps or creates the certificate, and returns
// the pairing line the app scans or pastes: offping://host:port[,host:port…]#<token>.<fingerprint>.
// address may list several host:port pairs separated by commas; the app tries them in that order.
func Pair(cfg *Config, address string, renewCert bool) (string, error) {
	var hosts, joined []string
	for _, a := range strings.Split(address, ",") {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		host, port, err := net.SplitHostPort(a)
		if err != nil || host == "" || port == "" {
			return "", errors.New("the address must be host:port, e.g. 100.64.0.1:8443 (several: separate with commas)")
		}
		hosts = append(hosts, host)
		joined = append(joined, net.JoinHostPort(host, port))
	}
	if len(joined) == 0 || len(joined) > 4 {
		return "", errors.New("give one to four addresses, e.g. 192.168.1.50:8443,100.64.0.1:8443")
	}
	fingerprint, err := ensureCertificate(cfg, hosts, renewCert)
	if err != nil {
		return "", fmt.Errorf("could not create the certificate: %w", err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	record, _ := json.Marshal(pairingRecord{TokenSHA256: tokenHash(token), Created: time.Now().UTC().Format(time.RFC3339)})
	if err := writePrivate(cfg.PairingFile, record); err != nil {
		return "", err
	}
	return fmt.Sprintf("offping://%s#%s.%s", strings.Join(joined, ","), token, fingerprint), nil
}

// tokenChecker compares a presented token with the stored hash in constant time.
func tokenChecker(cfg *Config) (func(string) bool, error) {
	data, err := os.ReadFile(cfg.PairingFile)
	if err != nil {
		return nil, err
	}
	var record pairingRecord
	if err := json.Unmarshal(data, &record); err != nil || len(record.TokenSHA256) != 64 {
		return nil, errors.New("pairing file is damaged: run `offping pair` again")
	}
	want := []byte(record.TokenSHA256)
	return func(token string) bool {
		return token != "" && subtle.ConstantTimeCompare([]byte(tokenHash(token)), want) == 1
	}, nil
}
