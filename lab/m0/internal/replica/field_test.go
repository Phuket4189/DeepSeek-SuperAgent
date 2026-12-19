//go:build fieldtrial

package replica

import (
	"fmt"
	"strings"
	"testing"
)

func TestFieldRosterRejectsUnboundHosts(t *testing.T) {
	peer := func(n int) string { return fmt.Sprintf("%d.%d.0.%d", 100, 64, n) }
	list := strings.Join([]string{peer(1), peer(2), peer(3)}, ",")
	for _, q := range [][3]string{
		{"a", peer(2) + ":0", list}, {"d", peer(1) + ":0", list}, {"a", "0.0.0.0:0", list},
		{"a", "127.0.0.1:9000", list}, {"a", peer(1) + ":0", ""}, {"a", peer(1) + ":22", list},
		{"a", peer(1) + ":0", list + ",other"}, {"a", peer(1) + ":0", strings.Replace(list, peer(2), peer(3), 1)},
		{"a", peer(1) + ":0", strings.Replace(list, peer(3), "192.0.2.5", 1)},
	} {
		if _, err := fieldRoster(q[0], q[1], q[2]); err == nil {
			t.Fatal("unexpected field roster")
		}
	}
	pins, err := fieldRoster("a", peer(1)+":0", list)
	if err != nil {
		t.Fatal(err)
	}
	m := Mesh{field: pins}
	if !m.endpointAllowed("b", peer(2)+":17788") || m.endpointAllowed("b", peer(3)+":17788") ||
		m.endpointAllowed("a", "127.0.0.1:1999") || m.endpointAllowed("b", peer(2)+":0") {
		t.Fatal("invalid pin enforcement")
	}
	if _, err := Bind(t.TempDir(), "a", peer(1)+":0"); err == nil {
		t.Fatal("default binder escaped loopback")
	}
}
