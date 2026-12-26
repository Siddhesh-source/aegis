package service

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"
)

// Client is a service that may ask for decisions.
type Client struct {
	Name       string   // what the rules of a policy call a credential
	Namespaces []string // the only ones it can use
	Signals    bool     // it may say how the service behind a limit is doing
}

// Clients finds a client by its credential. It never changes: a new file makes
// new Clients.
type Clients struct {
	tokens map[[sha256.Size]byte]token
	names  map[string]*Client // from certificates
}

type token struct {
	client  *Client
	expires time.Time // zero for never
}

// NewToken makes a credential, and the hash of it that belongs into the file
// of clients. It has 256 random bits, so a plain hash is enough: there is
// nothing to guess.
func NewToken() (secret, hash string) {
	b := make([]byte, 32)
	rand.Read(b) // never fails
	secret = "seki_" + hex.EncodeToString(b)
	h := sha256.Sum256([]byte(secret))
	return secret, hex.EncodeToString(h[:])
}

// ParseClients reads the file of clients. To rotate a credential, a client has
// two for a while. known says which namespaces exist.
func ParseClients(text []byte, known func(namespace string) bool) (*Clients, error) {
	var file struct {
		Clients []struct {
			Name       string   `json:"name"`
			Namespaces []string `json:"namespaces"`
			Tokens     []struct {
				SHA256  string    `json:"sha256"`
				Expires time.Time `json:"expires"`
			} `json:"tokens"`
			Certificates []string `json:"certificates"` // DNS names or URIs
			Signals      bool     `json:"signals"`
		} `json:"clients"`
	}
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&file); err != nil {
		return nil, fmt.Errorf("clients: %w", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("clients: text after the end")
	}
	all := &Clients{tokens: map[[sha256.Size]byte]token{}, names: map[string]*Client{}}
	seen := map[string]bool{}
	for i, c := range file.Clients {
		if c.Name == "" || seen[c.Name] {
			return nil, fmt.Errorf("clients: number %d needs a name of its own", i+1)
		}
		seen[c.Name] = true
		if len(c.Namespaces) == 0 {
			return nil, fmt.Errorf("clients: %s has no namespace", c.Name)
		}
		for _, n := range c.Namespaces {
			if !known(n) {
				return nil, fmt.Errorf("clients: %s names the namespace %q, which does not exist", c.Name, n)
			}
		}
		client := &Client{Name: c.Name, Namespaces: slices.Clone(c.Namespaces), Signals: c.Signals}
		for _, t := range c.Tokens {
			h, err := hex.DecodeString(t.SHA256)
			if err != nil || len(h) != sha256.Size {
				return nil, fmt.Errorf("clients: a token of %s is not a SHA-256 hash in hex", c.Name)
			}
			key := [sha256.Size]byte(h)
			if _, ok := all.tokens[key]; ok {
				return nil, fmt.Errorf("clients: a token of %s is used twice", c.Name)
			}
			all.tokens[key] = token{client, t.Expires}
		}
		for _, n := range c.Certificates {
			if n == "" || all.names[n] != nil {
				return nil, fmt.Errorf("clients: a certificate of %s is empty or used twice", c.Name)
			}
			all.names[n] = client
		}
	}
	return all, nil
}

// find returns the client of a credential. A token that is sent has to be
// right, whatever the certificate says. The certificate was verified by TLS;
// its end is checked again because a connection can outlive it.
func (c *Clients) find(secret string, cert *x509.Certificate, now time.Time) *Client {
	if secret != "" {
		// Looking up a hash tells an attacker nothing useful by its timing.
		t, ok := c.tokens[sha256.Sum256([]byte(secret))]
		if !ok || !t.expires.IsZero() && !now.Before(t.expires) {
			return nil
		}
		return t.client
	}
	if cert == nil || now.After(cert.NotAfter) {
		return nil
	}
	for _, u := range cert.URIs {
		if client := c.names[u.String()]; client != nil {
			return client
		}
	}
	for _, n := range cert.DNSNames {
		if client := c.names[n]; client != nil {
			return client
		}
	}
	return nil
}
