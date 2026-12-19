package link

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/fleet"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/pair"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

func node(t *testing.T, core *fleet.Store, label, addr string) *fleet.Store {
	t.Helper()
	d, err := pair.Create(filepath.Join(t.TempDir(), "mesh"), label, addr, []string{"analyze", "hash"})
	if err != nil {
		t.Fatal(err)
	}
	if core != nil {
		invitation, err := core.Enroll(d.Card, d.Card.ID, d.Card.Tools)
		if err != nil {
			t.Fatal(err)
		}
		if err = d.Join(invitation, core.Identity.Card.ID); err != nil {
			t.Fatal(err)
		}
	}
	s, err := fleet.Open(d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}
func TestLiveConnectionRevocation(t *testing.T) {
	ln := listen(t)
	defer ln.Close()
	core := node(t, nil, "core", ln.Addr().String())
	clientDB := node(t, core, "worker", "")
	srv, err := server(core)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	conn, err := client(clientDB.Identity)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	c := wire.NewFleetClient(conn)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	msg, err := clientDB.Next(&wire.Capability{Os: "linux", Arch: "amd64", Cores: 4, Tools: []string{"hash"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Exchange(ctx, msg); err != nil {
		t.Fatal("authorized link", err)
	}
	msg.Core = "bogus"
	if _, err = c.Exchange(ctx, msg); status.Code(err) != codes.InvalidArgument {
		t.Fatal("bad core id", err)
	}
	msg.Core = core.Identity.Card.ID
	if err = core.Revoke(clientDB.Identity.Card.ID, clientDB.Identity.Membership.Grant); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Exchange(ctx, msg); status.Code(err) != codes.PermissionDenied {
		t.Fatal("old connection", err)
	}
	srv.Stop()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	for deadline := time.Now().Add(12 * time.Second); time.Now().Before(deadline); {
		if fn() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("timed out waiting for fleet convergence")
}
func testActor(t *testing.T, s *fleet.Store, os string) (*Actor, func()) {
	t.Helper()
	ctx, stop := context.WithCancel(t.Context())
	a := New(s)
	a.period = 120 * time.Millisecond
	a.measure = func(_ context.Context, tools []string) *wire.Capability {
		return &wire.Capability{Sampled: true, Os: os, Arch: "amd64", Cores: 8, AvailableMib: 4096, Tools: tools}
	}
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	live := true
	finish := func() {
		if live {
			live = false
			stop()
			select {
			case err := <-done:
				if err != nil && !errors.Is(err, context.Canceled) {
					t.Error(err)
				}
			case <-time.After(8 * time.Second):
				t.Error("shutdown timeout")
			}
		}
	}
	t.Cleanup(finish)
	return a, finish
}
func TestThreeActorsDisconnectedSubmission(t *testing.T) {
	ln := listen(t)
	addr := ln.Addr().String()
	ln.Close()
	core := node(t, nil, "Mac", addr)
	win := node(t, core, "Windows", "")
	lin := node(t, core, "Linux", "")
	_, down := testActor(t, core, "darwin")
	sender, _ := testActor(t, win, "windows")
	_, _ = testActor(t, lin, "linux")
	eventually(t, func() bool {
		s, err := win.Status()
		return err == nil && s.Online && len(s.Members) == 3
	})
	down()
	body := "item,n\nA,2\nB,4\n"
	id, err := win.Submit("", &wire.Input{Goal: "report", Filename: "a.csv", Tool: "analyze", TargetOs: "linux", Body: []byte(body), Sha256: task.SHA(body)}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	sender.Poke()
	eventually(t, func() bool { return sender.Warning() != "" })
	st, err := win.Status()
	if err != nil || st.Waiting != 1 || len(st.Tasks) != 0 {
		t.Fatal("not queued")
	}
	testActor(t, core, "darwin")
	eventually(t, func() bool {
		a, e1 := core.View(id)
		b, e2 := win.View(id)
		c, e3 := lin.View(id)
		return e1 == nil && e2 == nil && e3 == nil && a.State == "ready" && a.Executor == lin.Identity.Card.ID && proto.Equal(a, b) && proto.Equal(b, c)
	})
	if sender.Warning() != "" {
		t.Fatal("warning not cleared")
	}
}
