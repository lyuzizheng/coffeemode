// Package service wires domain service singletons from initialized DAL repositories
// and external integration clients.
package service

import (
	"coffeemode-api/config"
	dalauth "coffeemode-api/dal/auth"
	dalcafes "coffeemode-api/dal/cafes"
	dalcheckins "coffeemode-api/dal/checkins"
	dalimages "coffeemode-api/dal/images"
	"coffeemode-api/dal/model"
	dalnav "coffeemode-api/dal/navigations"
	"coffeemode-api/dal/postgres"
	dalprofile "coffeemode-api/dal/profile"
	dalsearch "coffeemode-api/dal/search"
	dalstats "coffeemode-api/dal/stats"
	dalsystem "coffeemode-api/dal/system"
	"coffeemode-api/integration/imageservice"
	"coffeemode-api/integration/mapkit"
	"coffeemode-api/integration/poiservice"
	"coffeemode-api/integration/turnstile"
	serviceauth "coffeemode-api/service/auth"
	servicecafes "coffeemode-api/service/cafes"
	servicecheckins "coffeemode-api/service/checkins"
	serviceimages "coffeemode-api/service/images"
	servicenav "coffeemode-api/service/navigations"
	serviceonboarding "coffeemode-api/service/onboarding"
	serviceplaces "coffeemode-api/service/places"
	serviceprofile "coffeemode-api/service/profile"
	servicesearch "coffeemode-api/service/search"
	servicestats "coffeemode-api/service/stats"
	servicesystem "coffeemode-api/service/system"
)

// Init initializes all domain services.
func Init() {
	pool := postgres.GetPool()
	queries := model.New(pool)

	systemRepo := dalsystem.NewRepository(queries)
	servicesystem.Init(systemRepo, config.AppConfig.AppVersion, config.AppConfig.Environment, mapkit.GetClient())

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

	statsRepo := dalstats.NewRepository(pool, queries)
	servicestats.Init(statsRepo)

	cafesRepo := dalcafes.NewRepository(pool, queries)
	servicecafes.Init(
		cafesRepo,
		servicestats.GetService(),
		serviceplaces.GetService(),
		serviceimages.GetService(),
	)

	checkinsRepo := dalcheckins.NewRepository(pool, queries)
	servicecheckins.Init(
		checkinsRepo,
		servicestats.GetService(),
		serviceimages.GetService(),
	)

	navRepo := dalnav.NewRepository(queries)
	servicenav.Init(navRepo)

	profileRepo := dalprofile.NewRepository(pool, queries)
	serviceprofile.Init(
		profileRepo,
		servicestats.GetService(),
		serviceimages.GetService(),
	)

	serviceonboarding.Init(serviceprofile.GetService())

	searchRepo := dalsearch.NewRepository(pool, queries)
	servicesearch.Init(searchRepo, poiservice.GetClient())
}
