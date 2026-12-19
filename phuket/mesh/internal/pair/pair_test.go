package pair

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func device(t *testing.T, name, addr string) *Identity {
	t.Helper()
	i, err := Create(filepath.Join(t.TempDir(), "设备 "+name), name, addr, []string{"hash", "analyze"})
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestAddressScope(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:99", "127.0.0.1:0", "10.0.0.1", "192.0.2.1:5555", "public.invalid:90", "[::]:4", "224.0.0.1:22", "169.254.1.1:123"} {
		if ValidAddress(addr) {
			t.Fatal(addr)
		}
	}
	for _, addr := range []string{"127.0.0.1:10000", "10.0.0.1:4400", "192.168.1.1:11888"} {
		if !ValidAddress(addr) {
			t.Fatal(addr)
		}
	}
}
func TestInvitationScopeAndExpiry(t *testing.T) {
	core := device(t, "个人核心", "127.0.0.1:4550")
	user := device(t, "B", "")
	other := device(t, "B", "")
	if core.Card.ID == user.Card.ID || other.Card.ID == user.Card.ID {
		t.Fatal("device label used as id")
	}
	if _, err := Create(user.Home, "B", "", nil); err == nil {
		t.Fatal("overwrote key")
	}
	if _, err := core.Issue(user.Card, other.Card.ID, nil); err == nil {
		t.Fatal("wrong peer pin")
	}
	if _, err := core.Issue(user.Card, user.Card.ID, []string{"execute"}); err == nil {
		t.Fatal("broader tools")
	}
	inv, err := core.Issue(user.Card, user.Card.ID, []string{"hash"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(inv)
	for _, peer := range []*Identity{core, user} {
		k, err := os.ReadFile(filepath.Join(peer.Home, keyFile))
		if err != nil || bytes.Contains(b, k) || strings.Contains(string(b), "PrivateKey") {
			t.Fatal("private enrollment material")
		}
	}
	if err = other.Join(inv, core.Card.ID); err == nil {
		t.Fatal("other device")
	}
	if err = user.Join(inv, other.Card.ID); err == nil {
		t.Fatal("wrong core")
	}
	for _, edit := range []func(*Invitation){
		func(m *Invitation) { m.Endpoint = "127.0.0.1:5555" },
		func(m *Invitation) { m.Tools = []string{"analyze"} },
		func(m *Invitation) { m.Grant = strings.Repeat("9", 32) },
		func(m *Invitation) { m.Core.Label = "elsewhere" },
		func(m *Invitation) { m.Version++ },
	} {
		v := inv
		edit(&v)
		if user.Join(v, core.Card.ID) == nil {
			t.Fatal("altered invitation accepted")
		}
	}
	expired := inv.Enrollment
	expired.ClaimBy = time.Now().Add(-time.Second).UnixMilli()
	if !errors.Is(user.Join(core.sign(expired), core.Card.ID), ErrExpired) {
		t.Fatal("expired invitation")
	}
	if err = user.Join(inv, core.Card.ID); err != nil {
		t.Fatal(err)
	}
	if user.Join(inv, core.Card.ID) == nil {
		t.Fatal("second enrollment")
	}
	loaded, err := Load(user.Home)
	if err != nil || !loaded.Allowed() || loaded.IsCore() || loaded.Card.ID != user.Card.ID {
		t.Fatal("identity lost", err)
	}
	if _, err = loaded.Issue(other.Card, other.Card.ID, nil); err == nil {
		t.Fatal("non-core admission")
	}
}

func testLink(t *testing.T, server, client *tls.Config, ok bool) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	wait := make(chan error, 1)
	go func() {
		n, e := ln.Accept()
		if e != nil {
			wait <- e
			return
		}
		defer n.Close()
		_ = n.SetDeadline(time.Now().Add(3 * time.Second))
		c := tls.Server(n, server)
		if e = c.Handshake(); e == nil {
			_, e = Peer(c.ConnectionState())
			if e == nil {
				_, e = c.Write([]byte("ok"))
			}
		}
		wait <- e
	}()
	n, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = n.SetDeadline(time.Now().Add(3 * time.Second))
	c := tls.Client(n, client)
	buf := make([]byte, 2)
	_, err = io.ReadFull(c, buf)
	n.Close()
	remote := <-wait
	if (err == nil && remote == nil && string(buf) == "ok") != ok {
		t.Fatalf("expected link=%v, server=%v, client=%v", ok, remote, err)
	}
}

func TestPinnedMutualTLS(t *testing.T) {
	core := device(t, "Mac", "127.0.0.1:4400")
	user := device(t, "worker", "")
	inv, err := core.Issue(user.Card, user.Card.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = user.Join(inv, core.Card.ID); err != nil {
		t.Fatal(err)
	}
	cards := []Card{user.Card}
	server, err := core.ServerTLS(func() ([]Card, error) { return cards, nil })
	if err != nil {
		t.Fatal(err)
	}
	client, err := user.ClientTLS()
	if err != nil {
		t.Fatal(err)
	}
	testLink(t, server, client, true)
	cards = nil
	testLink(t, server, client, false)
	cards = []Card{user.Card}
	another := device(t, "Mac", "127.0.0.1:4400")
	impostor, err := another.ServerTLS(func() ([]Card, error) { return cards, nil })
	if err != nil {
		t.Fatal(err)
	}
	testLink(t, impostor, client, false)
	client.Certificates = nil
	testLink(t, server, client, false)
}
