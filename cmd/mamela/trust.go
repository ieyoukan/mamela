package main

import (
	"github.com/ieyoukan/mamela/internal/provider/external"
)

// checkTrust checks the declaration's Pomes against the ones the operator trusts with a root
// capability (ADR 0018): warnings without strict_pins, an error with it or when a trusted Pome is
// not the pinned one.
func checkTrust(dir string, t tools, providersFile string) ([]string, error) {
	cfg, err := external.LoadConfig(providersFile)
	if err != nil {
		return nil, err
	}
	deps, err := external.Dependencies(dir, t.pomeCache)
	if err != nil {
		return nil, err
	}
	return cfg.CheckTrust(deps)
}
