// Package pair provisions isolated, address-independent device identities.
// Only public cards and one enrollment for a specific device leave its home.
package pair

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

const (
	serverName       = "personal-core.phuket.invalid"
	CardFile         = "public-card.json"
	bindingFile      = "membership.json"
	keyFile          = "device.key"
	invitationWindow = 20 * time.Minute
	trial            = 7 * 24 * time.Hour
)

var (
	ErrInvalid = errors.New("设备信息、授权或指纹无效")
	ErrExpired = errors.New("授权已过期")
	labelRule  = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._ -]{0,39}$`)
	idRule     = regexp.MustCompile(`^[a-f0-9]{32}$`)
	tailRange  = netip.MustParsePrefix("100.64.0.0/10")
)

type Card struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	DER   []byte   `json:"certificate"`
	Tools []string `json:"tools"`
}
type Enrollment struct {
	Version   uint32   `json:"protocol"`
	Workspace string   `json:"workspace"`
	Core      Card     `json:"core"`
	Endpoint  string   `json:"endpoint"`
	Peer      string   `json:"device"`
	Grant     string   `json:"grant"`
	Tools     []string `json:"tools"`
	ClaimBy   int64    `json:"claim_by_ms"`
	Until     int64    `json:"expires_ms"`
}
type Invitation struct {
	Enrollment
	Signature []byte `json:"signature"`
}
type Identity struct {
	Home       string
	Card       Card
	tlsCert    tls.Certificate
	Membership Invitation
}

func (i *Identity) IsCore() bool  { return i.Card.ID != "" && i.Card.ID == i.Membership.Core.ID }
func (i *Identity) Paired() bool  { return i.Membership.Peer != "" }
func (i *Identity) Allowed() bool { return i.Paired() && i.Membership.Until > task.Now() }
func ValidAddress(raw string) bool {
	ep, err := netip.ParseAddrPort(raw)
	ip := ep.Addr()
	return err == nil && ep.Port() != 0 && ip.Is4() && (ip.IsPrivate() || ip.IsLoopback() || tailRange.Contains(ip))
}
func ValidTools(names []string) bool {
	if len(names) > 2 {
		return false
	}
	for i, n := range names {
		if (n != "analyze" && n != "hash") || slices.Contains(names[:i], n) {
			return false
		}
	}
	return true
}
func subset(part, all []string) bool {
	if !ValidTools(part) {
		return false
	}
	for _, name := range part {
		if !slices.Contains(all, name) {
			return false
		}
	}
	return true
}
func deviceID(cert *x509.Certificate) string {
	h := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return hex.EncodeToString(h[:])
}
func (c Card) Certificate() (*x509.Certificate, error) {
	if len(c.DER) > 4096 || !labelRule.MatchString(c.Label) || task.Sensitive(c.Label) || !ValidTools(c.Tools) {
		return nil, ErrInvalid
	}
	cert, err := x509.ParseCertificate(c.DER)
	if err != nil || cert.PublicKeyAlgorithm != x509.Ed25519 || cert.IsCA || deviceID(cert) != c.ID || cert.Subject.CommonName != c.Label {
		return nil, ErrInvalid
	}
	// Bind both name and execution consent to the public card. Membership
	// and the user's authorization still have to be checked separately.
	// X.509 encodes the units as a SET, so DER order can differ from lexical order.
	units := slices.Clone(cert.Subject.OrganizationalUnit)
	slices.Sort(units)
	if !slices.Equal(units, c.Tools) || cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature) != nil {
		return nil, ErrInvalid
	}
	if time.Now().Before(cert.NotBefore) || !time.Now().Before(cert.NotAfter) {
		return nil, ErrExpired
	}
	return cert, nil
}

func safeHome(home string, create bool) error {
	if home == "" || !filepath.IsAbs(home) {
		return errors.New("需要独立的绝对工作目录")
	}
	if create {
		if err := os.MkdirAll(home, 0700); err != nil {
			return err
		}
	}
	info, err := os.Lstat(home)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return errors.New("请选择仅本人可读写的专用目录")
	}
	return nil
}
func read(path string, private bool) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 24<<10 || private && runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(info, fi) {
		return nil, ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, 24<<10+1))
	if err != nil || len(b) > 24<<10 {
		return nil, ErrInvalid
	}
	return b, nil
}
func ReadPublic(path string, dst any) error {
	b, err := read(path, false)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(dst) != nil || d.Decode(new(any)) != io.EOF {
		return ErrInvalid
	}
	return nil
}
func exclusive(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
func WritePublic(path string, v any) error {
	switch v.(type) {
	case Card, Invitation:
	default:
		return ErrInvalid
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return exclusive(path, append(b, '\n'))
}

func Create(home, label, endpoint string, tools []string) (*Identity, error) {
	if endpoint != "" && !ValidAddress(endpoint) || !labelRule.MatchString(label) || task.Sensitive(label) || !ValidTools(tools) {
		return nil, ErrInvalid
	}
	if err := safeHome(home, true); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return nil, err
	}
	if len(entries) != 0 {
		return nil, errors.New("初始化需要空目录，已有设备不会被覆盖")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return nil, err
	}
	tools = slices.Clone(tools)
	slices.Sort(tools)
	template := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: label, OrganizationalUnit: tools},
		NotBefore: time.Now().Add(-5 * time.Minute), NotAfter: time.Now().Add(365 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		DNSNames: []string{serverName}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, pub, priv)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	card := Card{ID: deviceID(cert), Label: label, DER: der, Tools: tools}
	if _, err = card.Certificate(); err != nil {
		return nil, err
	}
	key, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	if err = exclusive(filepath.Join(home, keyFile), key); err != nil {
		return nil, err
	}
	if err = WritePublic(filepath.Join(home, CardFile), card); err != nil {
		return nil, err
	}
	i, err := Load(home)
	if err != nil {
		return nil, err
	}
	if endpoint != "" {
		now := time.Now()
		inv := i.sign(Enrollment{Version: wire.Major, Workspace: task.ID(), Core: card, Endpoint: endpoint, Peer: card.ID,
			Grant: task.ID(), Tools: tools, ClaimBy: now.Add(invitationWindow).UnixMilli(), Until: now.Add(trial).UnixMilli()})
		if err = i.bind(inv, card.ID); err != nil {
			return nil, err
		}
	}
	return i, nil
}
func Load(home string) (*Identity, error) {
	if err := safeHome(home, false); err != nil {
		return nil, err
	}
	i := &Identity{Home: home}
	if err := ReadPublic(filepath.Join(home, CardFile), &i.Card); err != nil {
		return nil, err
	}
	cert, err := i.Card.Certificate()
	if err != nil {
		return nil, err
	}
	b, err := read(filepath.Join(home, keyFile), true)
	if err != nil {
		return nil, err
	}
	defer clear(b)
	key, err := x509.ParsePKCS8PrivateKey(b)
	if err != nil {
		return nil, ErrInvalid
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok || !priv.Public().(ed25519.PublicKey).Equal(cert.PublicKey) {
		return nil, ErrInvalid
	}
	i.tlsCert = tls.Certificate{Certificate: [][]byte{i.Card.DER}, PrivateKey: priv, Leaf: cert}
	var inv Invitation
	if err = ReadPublic(filepath.Join(home, bindingFile), &inv); errors.Is(err, os.ErrNotExist) {
		return i, nil
	} else if err != nil {
		return nil, err
	}
	if err = inv.Verify(i.Card, inv.Core.ID, false); err != nil {
		return nil, err
	}
	i.Membership = inv
	return i, nil
}

func proof(e Enrollment) []byte {
	b, _ := json.Marshal(e)
	return append([]byte("phuket/enrollment/v1\n"), b...)
}
func (i *Identity) sign(e Enrollment) Invitation {
	return Invitation{Enrollment: e, Signature: ed25519.Sign(i.tlsCert.PrivateKey.(ed25519.PrivateKey), proof(e))}
}
func (i *Identity) Issue(card Card, pin string, tools []string) (Invitation, error) {
	if !i.IsCore() || !i.Allowed() || pin != card.ID || card.ID == i.Card.ID || !subset(tools, card.Tools) {
		return Invitation{}, ErrInvalid
	}
	if _, err := card.Certificate(); err != nil {
		return Invitation{}, err
	}
	e := Enrollment{Version: wire.Major, Workspace: i.Membership.Workspace, Core: i.Card, Endpoint: i.Membership.Endpoint, Peer: card.ID,
		Grant: task.ID(), Tools: slices.Clone(tools), ClaimBy: min(time.Now().Add(invitationWindow).UnixMilli(), i.Membership.Until), Until: i.Membership.Until}
	return i.sign(e), nil
}
func (v Invitation) Verify(card Card, expected string, first bool) error {
	if v.Version != wire.Major || v.Peer != card.ID || v.Core.ID != expected || !idRule.MatchString(v.Grant) || !idRule.MatchString(v.Workspace) || !ValidAddress(v.Endpoint) || !subset(v.Tools, card.Tools) {
		return ErrInvalid
	}
	cert, err := v.Core.Certificate()
	if err != nil || !ed25519.Verify(cert.PublicKey.(ed25519.PublicKey), proof(v.Enrollment), v.Signature) {
		return ErrInvalid
	}
	if v.Until <= task.Now() || first && v.ClaimBy <= task.Now() {
		return ErrExpired
	}
	return nil
}
func (i *Identity) bind(inv Invitation, pin string) error {
	if i.Paired() {
		return errors.New("此设备已经配对")
	}
	if err := inv.Verify(i.Card, pin, true); err != nil {
		return err
	}
	if err := WritePublic(filepath.Join(i.Home, bindingFile), inv); err != nil {
		return err
	}
	i.Membership = inv
	return nil
}
func (i *Identity) Join(inv Invitation, pin string) error {
	if inv.Core.ID == i.Card.ID || strings.TrimSpace(pin) == "" {
		return ErrInvalid
	}
	return i.bind(inv, pin)
}
