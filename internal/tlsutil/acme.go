package tlsutil

import (
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"
)

// NewACME returns an ACME certificate manager restricted to domains. Certificates are cached in dir (0700).
// TLS-ALPN-01 is answered on the HTTPS listener; HTTP-01 through Manager.HTTPHandler on the port-80 listener.
// Renewal is handled by autocert (it renews about 30 days before expiry). directory overrides the ACME directory URL
// (Let's Encrypt staging or a Pebble test CA, S-5); empty uses the production Let's Encrypt endpoint.
func NewACME(dir string, domains []string, email, directory string) *autocert.Manager {
	m := &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		Cache:      autocert.DirCache(dir),
		HostPolicy: autocert.HostWhitelist(domains...),
		Email:      email,
	}
	if directory != "" {
		m.Client = &acme.Client{DirectoryURL: directory}
	}
	return m
}
