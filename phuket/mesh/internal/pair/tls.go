package pair

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
)

// The coordinator rebuilds the enrolled client roots for every handshake.
// Recheck authorization at every exchange too: a connection may outlive a grant.
func (i *Identity) ServerTLS(peers func() ([]Card, error)) (*tls.Config, error) {
	if !i.IsCore() || !i.Allowed() {
		return nil, ErrInvalid
	}
	base := &tls.Config{
		Certificates: []tls.Certificate{i.tlsCert},
		MinVersion:   tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert,
		NextProtos: []string{"h2"}, SessionTicketsDisabled: true,
	}
	base.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		if !i.Allowed() {
			return nil, ErrExpired
		}
		cards, err := peers()
		if err != nil {
			return nil, err
		}
		roots := x509.NewCertPool()
		pins := map[string][]byte{}
		for _, card := range cards {
			cert, err := card.Certificate()
			if errors.Is(err, ErrExpired) {
				continue
			}
			if err != nil {
				return nil, err
			}
			roots.AddCert(cert)
			pins[card.ID] = card.DER
		}
		cfg := base.Clone()
		cfg.GetConfigForClient = nil
		cfg.ClientCAs = roots
		cfg.VerifyConnection = func(s tls.ConnectionState) error {
			id, err := Peer(s)
			if err != nil || !bytes.Equal(pins[id], s.PeerCertificates[0].Raw) {
				return ErrInvalid
			}
			return nil
		}
		return cfg, nil
	}
	return base, nil
}
func (i *Identity) ClientTLS() (*tls.Config, error) {
	if !i.Allowed() || i.IsCore() {
		return nil, ErrInvalid
	}
	cert, err := i.Membership.Core.Certificate()
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	cfg := &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{i.tlsCert},
		NextProtos: []string{"h2"}, ServerName: serverName}
	cfg.VerifyConnection = func(s tls.ConnectionState) error {
		id, err := Peer(s)
		if err != nil || id != i.Membership.Core.ID || !bytes.Equal(s.PeerCertificates[0].Raw, cert.Raw) {
			return ErrInvalid
		}
		return nil
	}
	return cfg, nil
}
func Peer(state tls.ConnectionState) (string, error) {
	if len(state.PeerCertificates) != 1 || len(state.VerifiedChains) == 0 || state.Version < tls.VersionTLS13 {
		return "", ErrInvalid
	}
	return deviceID(state.PeerCertificates[0]), nil
}
