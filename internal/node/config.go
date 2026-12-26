// Package node runs Seki as a server: it reads the configuration, opens the
// backends, listens, reloads credentials and stops without losing a request.
package node

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Siddhesh-source/seki/internal/policy"
)

// Config is the file that a node starts with. Paths are relative to it, and
// secrets are always files of their own. docs/OPERATIONS.md describes it.
type Config struct {
	Listen struct {
		REST  string `json:"rest"`
		GRPC  string `json:"grpc"`
		Admin string `json:"admin"` // health and metrics, without credentials: keep it private
	} `json:"listen"`

	TLS *struct {
		Certificate       string `json:"certificate"`
		Key               string `json:"key"`
		ClientCA          string `json:"client_ca"`           // to accept certificates of clients
		RequireClientCert bool   `json:"require_client_cert"` // even if they have a token
	} `json:"tls"`
	Plaintext bool `json:"plaintext"` // has to be said: tokens are readable on the way

	Redis *struct {
		Addresses    []string        `json:"addresses"`
		Master       string          `json:"master"` // the addresses are Sentinels
		Cluster      bool            `json:"cluster"`
		Username     string          `json:"username"`
		PasswordFile string          `json:"password_file"`
		CA           string          `json:"ca"` // use TLS and trust this
		Pool         int             `json:"pool"`
		Timeout      policy.Duration `json:"timeout"` // for one call; then the failure mode decides
	} `json:"redis"`
	Postgres *struct {
		DSNFile string          `json:"dsn_file"`
		Pool    int             `json:"pool"`
		Timeout policy.Duration `json:"timeout"`
	} `json:"postgres"`

	KeySecretFile string   `json:"key_secret_file"` // all nodes need the same
	Policies      []string `json:"policies"`        // one file for each namespace, or control
	Clients       string   `json:"clients"`

	// Control brings the policies from a database, and changes them while the
	// node runs.
	Control *struct {
		DSNFile   string `json:"dsn_file"`
		Snapshots string `json:"snapshots"` // a folder for the last good policies
		Name      string `json:"name"`      // of this node, its host name if not set
		Listen    string `json:"listen"`    // where operators manage policies, if this node lets them
		Operators string `json:"operators"` // who they are, and their roles
	} `json:"control"`

	Timeout     policy.Duration `json:"timeout"`         // for one decision
	MaxInFlight int             `json:"max_in_flight"`   // decisions at once
	Share       float64         `json:"namespace_share"` // of max_in_flight, for one namespace
	Drain       policy.Duration `json:"drain"`           // from "not ready" to closing: load balancers need time to notice

	Traces *struct {
		Endpoint  string          `json:"endpoint"` // host:port of an OTLP collector, gRPC
		Plaintext bool            `json:"plaintext"`
		Share     float64         `json:"share"`
		Slow      policy.Duration `json:"slow"`
	} `json:"traces"`
}

// ReadConfig reads and checks a file.
func ReadConfig(path string) (*Config, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{Timeout: policy.Duration(time.Second), MaxInFlight: 64 * runtime.GOMAXPROCS(0), Drain: policy.Duration(5 * time.Second)}
	c.Listen.REST, c.Listen.GRPC, c.Listen.Admin = ":8080", ":8081", "127.0.0.1:9090"
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: text after the end", path)
	}
	if c.Share == 0 {
		if c.Share = 1; len(c.Policies) > 1 || c.Control != nil {
			c.Share = .5
		}
	}
	if c.Control != nil && c.Control.Name == "" {
		if c.Control.Name, err = os.Hostname(); err != nil {
			return nil, err
		}
	}
	if c.Redis != nil && c.Redis.Timeout == 0 {
		c.Redis.Timeout = policy.Duration(20 * time.Millisecond)
	}
	if c.Postgres != nil && c.Postgres.Timeout == 0 {
		c.Postgres.Timeout = policy.Duration(250 * time.Millisecond) // it waits for a standby
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.locate(filepath.Dir(path))
	return c, nil
}

func (c *Config) check() error {
	switch {
	case c.TLS == nil && !c.Plaintext:
		return errors.New(`needs tls, or "plaintext": true if something else protects the connection`)
	case c.TLS != nil && c.Plaintext:
		return errors.New("has tls and plaintext; choose one")
	case c.TLS != nil && (c.TLS.Certificate == "" || c.TLS.Key == ""):
		return errors.New("tls needs a certificate and a key")
	case c.TLS != nil && c.TLS.RequireClientCert && c.TLS.ClientCA == "":
		return errors.New("tls.require_client_cert needs tls.client_ca")
	case c.Redis == nil && c.Postgres == nil:
		return errors.New("needs redis, postgres or both")
	case c.Redis != nil && c.Redis.Pool < 1, c.Postgres != nil && c.Postgres.Pool < 1:
		return errors.New("each backend needs a pool size")
	case c.Postgres != nil && c.Postgres.DSNFile == "":
		return errors.New("postgres needs a dsn_file")
	case c.KeySecretFile == "" || c.Clients == "":
		return errors.New("needs key_secret_file and clients")
	case (len(c.Policies) == 0) == (c.Control == nil):
		return errors.New("needs policies from files or from control; choose one")
	case c.Control != nil && (c.Control.DSNFile == "" || c.Control.Snapshots == ""):
		return errors.New("control needs a dsn_file and a folder for snapshots")
	case c.Control != nil && (c.Control.Listen == "") != (c.Control.Operators == ""):
		return errors.New("control needs both listen and operators, or neither")
	case c.Timeout <= 0 || c.MaxInFlight < 1 || c.Drain < 0:
		return errors.New("timeout and max_in_flight must be positive, drain not negative")
	case c.Share < 0 || c.Share > 1:
		return errors.New("namespace_share is above 0 and at most 1")
	case c.Redis != nil && (c.Redis.Timeout <= 0 || 2*c.Redis.Timeout > c.Timeout),
		c.Postgres != nil && (c.Postgres.Timeout <= 0 || 2*c.Postgres.Timeout > c.Timeout):
		return errors.New("the timeout of a backend must be positive and at most half of timeout, or failure modes come too late")
	case c.Traces != nil && (c.Traces.Endpoint == "" || c.Traces.Share < 0 || c.Traces.Share > 1 || c.Traces.Slow <= 0):
		return errors.New("traces need an endpoint, a share from 0 to 1 and a duration that counts as slow")
	}
	return nil
}

func (c *Config) locate(folder string) {
	paths := []*string{&c.KeySecretFile, &c.Clients}
	for i := range c.Policies {
		paths = append(paths, &c.Policies[i])
	}
	if c.TLS != nil {
		paths = append(paths, &c.TLS.Certificate, &c.TLS.Key, &c.TLS.ClientCA)
	}
	if c.Redis != nil {
		paths = append(paths, &c.Redis.PasswordFile, &c.Redis.CA)
	}
	if c.Postgres != nil {
		paths = append(paths, &c.Postgres.DSNFile)
	}
	if c.Control != nil {
		paths = append(paths, &c.Control.DSNFile, &c.Control.Snapshots, &c.Control.Operators)
	}
	for _, p := range paths {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(folder, *p)
		}
	}
}

// secret reads a file with one secret. A newline at the end is not part of it.
func secret(path string) (string, error) {
	b, err := os.ReadFile(path)
	return strings.TrimRight(string(b), "\r\n"), err
}
