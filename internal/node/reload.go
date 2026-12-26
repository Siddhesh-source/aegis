package node

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync/atomic"
	"time"
)

// watched is a group of files that only make sense together. use gets their
// contents, and keeps the old ones if it returns an error.
type watched struct {
	what  string
	paths []string
	use   func(contents [][]byte) error
	last  [][]byte
}

// load reads the files, and uses them if they changed.
func (w *watched) load() (changed bool, err error) {
	contents := make([][]byte, len(w.paths))
	for i, p := range w.paths {
		if contents[i], err = os.ReadFile(p); err != nil {
			return false, err
		}
	}
	if w.last != nil && slices.EqualFunc(w.last, contents, bytes.Equal) {
		return false, nil
	}
	w.last = contents // a bad file is reported once, not every second
	return true, w.use(contents)
}

// keepLoading looks at the files every second until ctx ends. Asking works
// with every file system and with the mounted secrets of Kubernetes.
func keepLoading(ctx context.Context, log *slog.Logger, groups ...*watched) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	missing := map[*watched]bool{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		for _, w := range groups {
			changed, err := w.load()
			switch {
			case err != nil && (changed || !missing[w]):
				log.Error("kept the old files", "what", w.what, "error", err)
			case err == nil && changed:
				log.Info("reloaded", "what", w.what)
			}
			missing[w] = err != nil && !changed
		}
	}
}

// identity is what the node shows and trusts on its connections.
type identity struct {
	current atomic.Pointer[tls.Config]
	require bool
}

func (id *identity) set(contents [][]byte) error {
	cert, err := tls.X509KeyPair(contents[0], contents[1])
	if err != nil {
		return err
	}
	// A new Config has new keys for session tickets, so nobody resumes a
	// session that an old CA has let in.
	c := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2", "http/1.1"}}
	if len(contents) > 2 {
		c.ClientCAs = x509.NewCertPool()
		if !c.ClientCAs.AppendCertsFromPEM(contents[2]) {
			return errors.New("client_ca holds no certificate")
		}
		c.ClientAuth = tls.VerifyClientCertIfGiven
		if id.require {
			c.ClientAuth = tls.RequireAndVerifyClientCert
		}
	}
	id.current.Store(c)
	return nil
}

func (id *identity) config() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"},
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return id.current.Load(), nil }}
}

func trust(path string) (*tls.Config, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(text) {
		return nil, fmt.Errorf("%s holds no certificate", path)
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}, nil
}
