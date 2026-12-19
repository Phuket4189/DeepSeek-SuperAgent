//go:build fieldtrial

package replica

import (
	"errors"
	"net/netip"
	"strings"
)

var errRoster = errors.New("field trial requires three different pinned tailnet addresses")

func fieldRoster(id, bind, raw string) (map[string]netip.Addr, error) {
	names := []string{"a", "b", "c"}
	values := strings.Split(raw, ",")
	if len(values) != len(names) {
		return nil, errRoster
	}
	shared := netip.PrefixFrom(netip.AddrFrom4([4]byte{100, 64, 0, 0}), 10)
	pins := map[string]netip.Addr{}
	seen := map[netip.Addr]bool{}
	for i, value := range values {
		addr, err := netip.ParseAddr(value)
		if err != nil || !addr.Is4() || !shared.Contains(addr) || seen[addr] {
			return nil, errRoster
		}
		pins[names[i]] = addr
		seen[addr] = true
	}
	local, err := netip.ParseAddrPort(bind)
	if err != nil || pins[id] != local.Addr() || local.Port() != 0 && local.Port() < 1024 {
		return nil, errRoster
	}
	return pins, nil
}

// BindFieldTrial is absent from a normal release. Its complete ordered
// allowlist must be supplied before opening any network socket. Every peer
// also has its own pinned per-run TLS identity.
func BindFieldTrial(dir, id, address, addresses string) (*Mesh, error) {
	pins, err := fieldRoster(id, address, addresses)
	if err != nil {
		return nil, err
	}
	m, err := bind(dir, id, address)
	if err != nil {
		return nil, err
	}
	m.field = pins
	return m, nil
}
