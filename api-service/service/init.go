// Package service wires domain service singletons from initialized DAL repositories.
package service

import (
	"coffeemode-api/config"
	"coffeemode-api/dal/model"
	"coffeemode-api/dal/postgres"
	dalsystem "coffeemode-api/dal/system"
	servicesystem "coffeemode-api/service/system"
)

// Init initializes all domain services.
func Init() {
	pool := postgres.GetPool()
	queries := model.New(pool)

	systemRepo := dalsystem.NewRepository(queries)
	servicesystem.Init(systemRepo, config.AppConfig.AppVersion, config.AppConfig.Environment)
}
