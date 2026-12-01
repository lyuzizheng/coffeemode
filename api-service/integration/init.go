// Package integration initializes external HTTP clients (auth service, POI worker,
// image worker, Turnstile verifier, and Apple MapKit signer).
package integration

import (
	"strings"

	"coffeemode-api/config"
	"coffeemode-api/integration/authservice"
	"coffeemode-api/integration/imageservice"
	"coffeemode-api/integration/mapkit"
	"coffeemode-api/integration/poiservice"
	"coffeemode-api/integration/turnstile"
)

// Init initializes all outbound integration clients from runtime configuration.
func Init(cfg *config.Config) {
	if cfg == nil {
		cfg = &config.Config{}
	}

	authservice.Init(cfg.AuthServiceURL)
	poiservice.Init(cfg.POIServiceURL, cfg.POIServiceToken)
	imageservice.Init(cfg.ImageServiceURL, cfg.ImageServiceToken)
	turnstile.Init(turnstile.Config{
		SecretKey:     cfg.TurnstileSecretKey,
		IsProduction:  cfg.IsProduction(),
		SiteURL:       cfg.SiteURL,
		AllowedHosts:  cfg.AllowedHosts,
		SiteverifyURL: cfg.TurnstileSiteverifyURL,
	})

	mapkitOrigin := strings.TrimSpace(cfg.AppleMapKitOrigin)
	if mapkitOrigin == "" {
		mapkitOrigin = cfg.SiteURL
	}
	mapkit.Init(mapkit.Config{
		TeamID:     cfg.AppleMapKitTeamID,
		KeyID:      cfg.AppleMapKitKeyID,
		PrivateKey: cfg.AppleMapKitPrivateKey,
		Origin:     mapkitOrigin,
	})
}
