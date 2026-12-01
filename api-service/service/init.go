// Package service wires domain service singletons from initialized DAL repositories
// and external integration clients.
package service

import (
	"coffeemode-api/config"
	dalauth "coffeemode-api/dal/auth"
	dalimages "coffeemode-api/dal/images"
	"coffeemode-api/dal/model"
	"coffeemode-api/dal/postgres"
	dalsystem "coffeemode-api/dal/system"
	"coffeemode-api/integration/imageservice"
	"coffeemode-api/integration/mapkit"
	"coffeemode-api/integration/poiservice"
	"coffeemode-api/integration/turnstile"
	serviceauth "coffeemode-api/service/auth"
	serviceimages "coffeemode-api/service/images"
	serviceplaces "coffeemode-api/service/places"
	servicesystem "coffeemode-api/service/system"
)

// Init initializes all domain services.
func Init() {
	pool := postgres.GetPool()
	queries := model.New(pool)

	systemRepo := dalsystem.NewRepository(queries)
	servicesystem.Init(systemRepo, config.AppConfig.AppVersion, config.AppConfig.Environment)

	authRepo := dalauth.NewRepository(queries)
	serviceauth.Init(authRepo)

	serviceplaces.Init(
		poiservice.GetClient(),
		turnstile.GetClient(),
		mapkit.GetClient(),
	)

	imagesRepo := dalimages.NewRepository(queries)
	serviceimages.Init(
		imagesRepo,
		imageservice.GetClient(),
		serviceimages.NewProcessor(nil, nil),
	)
}
