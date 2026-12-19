// Package replica runs one fixed Raft voter per lab process. The standard
// build has only the loopback binder. Field trials need a separate build tag.
package replica

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hashicorp/raft"
)

type Endpoint struct {
	Address     string `json:"address"`
	Certificate []byte `json:"certificate"`
}

type identity struct {
	DER     []byte
	Private ed25519.PrivateKey
}

// Only the public certificate is exchanged over the parent's private pipes.
// Persist the identity for a restart of this voter, inside its temporary home.
func testIdentity(dir, id string) (tls.Certificate, error) {
	path := filepath.Join(dir, "test-identity")
	var key identity
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return tls.Certificate{}, e
		}
		now := time.Now()
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: id},
			DNSNames: []string{id + ".invalid"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(48 * time.Hour),
			KeyUsage:    x509.KeyUsageDigitalSignature,
			ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		}
		der, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
		if e != nil {
			return tls.Certificate{}, e
		}
		key = identity{der, priv}
		data, e := json.Marshal(key)
		if e != nil {
			return tls.Certificate{}, e
		}
		if e = os.WriteFile(path, data, 0600); e != nil {
			return tls.Certificate{}, e
		}
	} else if err != nil {
		return tls.Certificate{}, err
	} else if err = json.Unmarshal(raw, &key); err != nil {
		return tls.Certificate{}, err
	}
	if len(key.Private) != ed25519.PrivateKeySize {
		return tls.Certificate{}, errors.New("invalid test identity")
	}
	return tls.Certificate{Certificate: [][]byte{key.DER}, PrivateKey: key.Private}, nil
}

type wire struct {
	net.Conn
	owner *Mesh
}

func (w *wire) Close() error {
	w.owner.mu.Lock()
	delete(w.owner.active, w)
	w.owner.mu.Unlock()
	return w.Conn.Close()
}

// Traffic isolation closes *existing* Raft connections as well as new dials.
// Control via local stdin remains available to inspect the isolated side.
type Mesh struct {
	field    map[string]netip.Addr
	ln       net.Listener
	id       string
	cert     tls.Certificate
	peers    map[string]Endpoint
	byAddr   map[string]string
	server   *tls.Config
	mu       sync.Mutex
	active   map[*wire]bool
	cut      bool
	incoming chan net.Conn
	stop     chan struct{}
	closed   sync.Once
}

func loopback(address string) bool {
	a, err := netip.ParseAddrPort(address)
	return err == nil && a.Addr() == netip.MustParseAddr("127.0.0.1")
}
func Bind(dir, id, address string) (*Mesh, error) {
	if !loopback(address) || len(id) != 1 || id[0] < 'a' || id[0] > 'z' {
		return nil, errors.New("lab needs a-z and IPv4 loopback")
	}
	return bind(dir, id, address)
}
func bind(dir, id, address string) (*Mesh, error) {
	key, err := testIdentity(dir, id)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp4", address)
	if err != nil {
		return nil, err
	}
	return &Mesh{ln: ln, id: id, cert: key, active: map[*wire]bool{}, incoming: make(chan net.Conn), stop: make(chan struct{})}, nil
}
func (m *Mesh) Endpoint() Endpoint { return Endpoint{m.ln.Addr().String(), m.cert.Certificate[0]} }
func (m *Mesh) budget(local, remote time.Duration) time.Duration {
	if m.field != nil {
		return remote
	}
	return local
}
func (m *Mesh) endpointAllowed(id, address string) bool {
	if m.field == nil {
		return loopback(address)
	}
	ep, err := netip.ParseAddrPort(address)
	ip, ok := m.field[id]
	return ok && err == nil && ep.Addr() == ip && ep.Port() >= 1024
}
func (m *Mesh) configure(peers map[string]Endpoint) error {
	if m.field != nil && len(peers) != len(m.field) {
		return errors.New("field trial needs exactly its three pinned devices")
	}
	own, ok := peers[m.id]
	if !ok || own.Address != m.Addr().String() || !bytes.Equal(own.Certificate, m.cert.Certificate[0]) {
		return errors.New("local endpoint changed")
	}
	roots := x509.NewCertPool()
	m.byAddr = map[string]string{}
	for id, peer := range peers {
		if !m.endpointAllowed(id, peer.Address) || m.byAddr[peer.Address] != "" {
			return errors.New("invalid or repeated voter address")
		}
		crt, err := x509.ParseCertificate(peer.Certificate)
		if err != nil || crt.Subject.CommonName != id || crt.VerifyHostname(id+".invalid") != nil {
			return fmt.Errorf("bad peer %q", id)
		}
		m.byAddr[peer.Address] = id
		roots.AddCert(crt)
	}
	m.peers = peers
	m.server = &tls.Config{Certificates: []tls.Certificate{m.cert}, ClientCAs: roots, RootCAs: roots,
		ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS13}
	return nil
}
func (m *Mesh) Addr() net.Addr { return m.ln.Addr() }
func (m *Mesh) Isolate(cut bool) {
	m.mu.Lock()
	m.cut = cut
	if cut {
		for w := range m.active {
			_ = w.Conn.Close()
			delete(m.active, w)
		}
	}
	m.mu.Unlock()
}
func (m *Mesh) track(c net.Conn) (*wire, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-m.stop:
		m.cut = true
	default:
	}
	if m.cut {
		c.Close()
		return nil, net.ErrClosed
	}
	w := &wire{c, m}
	m.active[w] = true
	return w, nil
}
func (m *Mesh) Close() error {
	m.closed.Do(func() { close(m.stop); m.ln.Close(); m.Isolate(true) })
	return nil
}
func (m *Mesh) Accept() (net.Conn, error) {
	select {
	case c := <-m.incoming:
		return c, nil
	case <-m.stop:
		return nil, net.ErrClosed
	}
}

const controlTimeout = 2 * time.Second

func (m *Mesh) dial(id string, kind byte, timeout time.Duration) (net.Conn, error) {
	peer, ok := m.peers[id]
	if !ok {
		return nil, errors.New("unknown voter")
	}
	m.mu.Lock()
	cut := m.cut
	m.mu.Unlock()
	if cut {
		return nil, net.ErrClosed
	}
	if timeout <= 0 {
		timeout = controlTimeout
	}
	dialer := net.Dialer{Timeout: timeout}
	if m.field != nil {
		dialer.LocalAddr = net.TCPAddrFromAddrPort(netip.AddrPortFrom(m.field[m.id], 0))
	}
	c, err := dialer.Dial("tcp4", peer.Address)
	if err != nil {
		return nil, err
	}
	w, err := m.track(c)
	if err != nil {
		return nil, err
	}
	cfg := m.server.Clone()
	cfg.ServerName = id + ".invalid"
	s := tls.Client(w, cfg)
	s.SetDeadline(time.Now().Add(timeout))
	if err = s.Handshake(); err == nil && !bytes.Equal(peer.Certificate, s.ConnectionState().PeerCertificates[0].Raw) {
		err = errors.New("peer mismatch")
	}
	if err == nil {
		_, err = s.Write([]byte{kind})
	}
	if err != nil {
		w.Close()
		return nil, err
	}
	s.SetDeadline(time.Time{})
	return s, nil
}
func (m *Mesh) Dial(address raft.ServerAddress, timeout time.Duration) (net.Conn, error) {
	return m.dial(m.byAddr[string(address)], 'r', timeout)
}
func (m *Mesh) serve(handle func(string, wireCall) reply) {
	for {
		c, err := m.ln.Accept()
		if err != nil {
			return
		}
		if m.field != nil {
			source, err := netip.ParseAddrPort(c.RemoteAddr().String())
			trusted := false
			for id, ip := range m.field {
				if id != m.id && ip == source.Addr() {
					trusted = true
				}
			}
			if err != nil || !trusted {
				_ = c.Close()
				continue
			}
		}
		w, err := m.track(c)
		if err != nil {
			continue
		}
		go m.receive(w, handle)
	}
}
func (m *Mesh) receive(w *wire, handle func(string, wireCall) reply) {
	s := tls.Server(w, m.server)
	s.SetDeadline(time.Now().Add(m.budget(controlTimeout, 10*time.Second)))
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	var kind [1]byte
	if _, err := io.ReadFull(s, kind[:]); err != nil {
		return
	}
	cert := s.ConnectionState().PeerCertificates[0]
	actor := cert.Subject.CommonName
	if m.field != nil && !m.endpointAllowed(actor, s.RemoteAddr().String()) {
		return
	}
	if !bytes.Equal(m.peers[actor].Certificate, cert.Raw) {
		return
	}
	switch kind[0] {
	case 'r':
		s.SetDeadline(time.Time{})
		select {
		case m.incoming <- s:
			s = nil
		case <-m.stop:
		}
	case 'q':
		var call wireCall
		if json.NewDecoder(io.LimitReader(s, 64<<10)).Decode(&call) == nil {
			_ = json.NewEncoder(s).Encode(handle(actor, call))
		}
	}
}
func (m *Mesh) rpc(id string, call wireCall, timeout time.Duration) (reply, error) {
	c, err := m.dial(id, 'q', timeout)
	if err != nil {
		return reply{}, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(timeout))
	if err = json.NewEncoder(c).Encode(call); err != nil {
		return reply{}, err
	}
	var r reply
	err = json.NewDecoder(io.LimitReader(c, 64<<10)).Decode(&r)
	return r, err
}
