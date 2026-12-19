// Package link runs one bounded heartbeat exchange at a time. Workers never
// listen on the network. Only the explicitly bound private core accepts gRPC.
package link

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/fleet"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/pair"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/route"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

type inbound struct {
	wire.UnimplementedFleetServer
	core *fleet.Store
}

func (r *inbound) Exchange(ctx context.Context, req *wire.Request) (*wire.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	remote, ok := peer.FromContext(ctx)
	if !ok || remote.Addr == nil || !pair.ValidAddress(remote.Addr.String()) {
		return nil, status.Error(codes.Unauthenticated, "private link required")
	}
	info, ok := remote.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "client certificate required")
	}
	id, err := pair.Peer(info.State)
	if err != nil || id == r.core.Identity.Card.ID {
		return nil, status.Error(codes.Unauthenticated, "invalid device")
	}
	reply, err := r.core.Exchange(id, info.State.PeerCertificates[0].Raw, req)
	switch {
	case errors.Is(err, fleet.ErrDenied):
		return nil, status.Error(codes.PermissionDenied, "membership invalid")
	case errors.Is(err, fleet.ErrInvalid):
		return nil, status.Error(codes.InvalidArgument, "invalid protocol")
	case err != nil:
		return nil, status.Error(codes.Internal, "exchange not committed")
	}
	return reply, nil
}
func server(core *fleet.Store) (*grpc.Server, error) {
	cfg, err := core.Identity.ServerTLS(core.Cards)
	if err != nil {
		return nil, err
	}
	srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(cfg)), grpc.MaxRecvMsgSize(wire.FrameLimit),
		grpc.MaxSendMsgSize(wire.FrameLimit), grpc.MaxConcurrentStreams(4),
		grpc.ConnectionTimeout(10*time.Second), grpc.MaxHeaderListSize(16<<10))
	wire.RegisterFleetServer(srv, &inbound{core: core})
	return srv, nil
}
func client(id *pair.Identity) (*grpc.ClientConn, error) {
	cfg, err := id.ClientTLS()
	if err != nil {
		return nil, err
	}
	return grpc.NewClient("passthrough:///"+id.Membership.Endpoint,
		grpc.WithTransportCredentials(credentials.NewTLS(cfg)), grpc.WithNoProxy(),
		grpc.WithDisableServiceConfig(), grpc.WithDisableRetry(),
		grpc.WithConnectParams(grpc.ConnectParams{
			Backoff:           backoff.Config{BaseDelay: time.Second, Multiplier: 1.5, Jitter: 0.2, MaxDelay: 8 * time.Second},
			MinConnectTimeout: 7 * time.Second}),
		grpc.WithDefaultCallOptions(grpc.MaxCallSendMsgSize(wire.FrameLimit), grpc.MaxCallRecvMsgSize(wire.FrameLimit)))
}

type Actor struct {
	db      *fleet.Store
	wake    chan struct{}
	mu      sync.RWMutex
	warning string
	measure func(context.Context, []string) *wire.Capability
	period  time.Duration
}

func New(s *fleet.Store) *Actor {
	return &Actor{db: s, wake: make(chan struct{}, 1), measure: route.Measure, period: fleet.Heartbeat}
}
func (a *Actor) Poke() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}
func (a *Actor) Warning() string           { a.mu.RLock(); defer a.mu.RUnlock(); return a.warning }
func (a *Actor) setWarning(message string) { a.mu.Lock(); a.warning = message; a.mu.Unlock() }

type exchangeFunc func(ctx context.Context, in *wire.Request) (*wire.Response, error)

func (a *Actor) Run(parent context.Context) error {
	return a.WithLocal(parent, nil)
}

// WithLocal keeps the service lock until both the web entry point and the
// private transport have exited. A duplicate start cannot overwrite a ticket.
func (a *Actor) WithLocal(parent context.Context, local func(context.Context) error) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	lock, err := a.db.LockService()
	if err != nil {
		return err
	}
	defer lock.Close()
	if local == nil {
		return a.run(ctx)
	}
	done := make(chan error, 1)
	go func() { done <- local(ctx); cancel() }()
	err = a.run(ctx)
	cancel()
	return errors.Join(err, <-done)
}
func (a *Actor) run(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	me := a.db.Identity
	if !me.IsCore() {
		conn, err := client(me)
		if err != nil {
			return err
		}
		defer conn.Close()
		remote := wire.NewFleetClient(conn)
		return a.loop(ctx, func(ctx context.Context, in *wire.Request) (*wire.Response, error) {
			return remote.Exchange(ctx, in)
		})
	}
	srv, err := server(a.db)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp4", me.Membership.Endpoint)
	if err != nil {
		return errors.New("核心私网地址不可用或已被占用")
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln); cancel() }()
	err = a.loop(ctx, func(_ context.Context, in *wire.Request) (*wire.Response, error) {
		return a.db.Exchange(me.Card.ID, me.Card.DER, in)
	})
	srv.Stop()
	if e := <-done; e != nil && !errors.Is(e, grpc.ErrServerStopped) {
		return e
	}
	return err
}

func (a *Actor) loop(ctx context.Context, exchange exchangeFunc) error {
	var caps *wire.Capability
	var sampleAt time.Time
	for ctx.Err() == nil {
		if !a.db.Identity.Allowed() {
			return pair.ErrExpired
		}
		if caps == nil || time.Since(sampleAt) >= a.period {
			probe, stop := context.WithTimeout(ctx, 1500*time.Millisecond)
			caps = a.measure(probe, a.db.Identity.Membership.Tools)
			stop()
			sampleAt = time.Now()
		}
		if ctx.Err() != nil {
			break
		}
		req, err := a.db.Next(caps)
		if err != nil {
			return err
		}
		started := time.Now()
		call, stop := context.WithTimeout(ctx, 8*time.Second)
		res, err := exchange(call, req)
		stop()
		if ctx.Err() != nil {
			break
		}
		delay := a.period
		if err == nil {
			more, err := a.db.Apply(req, res, time.Since(started))
			if err != nil {
				return err
			}
			a.setWarning("")
			if more {
				delay = 20 * time.Millisecond
			}
		} else {
			if a.db.Identity.IsCore() {
				return err
			}
			switch status.Code(err) {
			case codes.PermissionDenied, codes.Unauthenticated:
				a.setWarning("核心未接受此设备授权，未提交的操作仍保留在本机")
			case codes.InvalidArgument:
				a.setWarning("核心未接受协议或能力信息，请检查版本")
			case codes.Internal:
				a.setWarning("核心未能确认本次处理，将使用同一编号核对")
			default:
				a.setWarning("暂时连不上固定核心，待发送的操作保留在本机")
			}
			delay += time.Duration(rand.IntN(750)) * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return nil
		case <-a.wake:
		case <-time.After(delay):
		}
	}
	return nil
}
