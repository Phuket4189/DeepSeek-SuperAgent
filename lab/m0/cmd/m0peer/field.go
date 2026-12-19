//go:build fieldtrial

package main

import (
	"flag"
	"os"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/replica"
)

func init() {
	pins := flag.String("trial-peers", "", "three disposable voters in a,b,c order")
	binder = func(dir, id, address string) (*replica.Mesh, error) {
		if *pins == "" {
			return replica.Bind(dir, id, address)
		}
		viewTimeout = 6 * time.Second
		// A lost control channel cannot leave a long-running test agent.
		time.AfterFunc(20*time.Minute, func() { os.Exit(75) })
		return replica.BindFieldTrial(dir, id, address, *pins)
	}
}
