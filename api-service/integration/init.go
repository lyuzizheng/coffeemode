// Package integration initializes external HTTP clients (auth service, POI worker, image worker).
package integration

import (
	"coffeemode-api/config"
	"coffeemode-api/integration/authservice"
)

// Init initializes all outbound integration clients from runtime configuration.
func Init(cfg *config.Config) {
	authURL := ""
	if cfg != nil {
		authURL = cfg.AuthServiceURL
	}
	authservice.Init(authURL)
}
