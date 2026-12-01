// Package navigations implements navigation intent recording and the return-visit prompt queue
// (Spec 0001, DG78/DG80/DG83/DG91).
package navigations

import (
	"context"
	"time"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	dalnav "coffeemode-api/dal/navigations"
	"coffeemode-api/dto"
	"coffeemode-api/util/validation"
)

const (
	// OutcomeVisited records that the user visited the cafe.
	OutcomeVisited = "visited"
	// OutcomeWontGo records that the user declined the cafe.
	OutcomeWontGo = "wont_go"
	// OutcomeNotYet defers the prompt until after the re-ask delay.
	OutcomeNotYet = "not_yet"
)

// Service defines the navigations domain operations.
type Service interface {
	Record(ctx context.Context, userID, cafeID string) (*dto.RecordedNavigation, error)
	NextPrompt(ctx context.Context, userID string) (*dto.NavPromptResponse, error)
	Resolve(ctx context.Context, userID, navID, outcome string) (*dto.ResolveNavigationResponse, error)
}

type serviceImpl struct {
	repo dalnav.Repository
}

var defaultService Service

// Init initializes the package-level navigations Service singleton.
func Init(repo dalnav.Repository) {
	defaultService = NewService(repo)
}

// GetService returns the initialized navigations Service singleton.
func GetService() Service {
	return defaultService
}

// SetService overrides the package-level navigations Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs a navigations Service.
func NewService(repo dalnav.Repository) Service {
	return &serviceImpl{repo: repo}
}

func promptParamsFromConfig() dalnav.PromptParams {
	pq := config.ProductConfig.PromptQueue
	return dalnav.PromptParams{
		MinAgeHours:     float64(pq.MinAgeHours),
		ExpiryDays:      float64(pq.ExpiryDays),
		ReaskDelayHours: float64(pq.ReaskDelayHours),
		MaxReasks:       pq.MaxReasks,
	}
}

// Record persists (or refreshes) a pending navigation intent for (userID, cafeID).
func (s *serviceImpl) Record(ctx context.Context, userID, cafeID string) (*dto.RecordedNavigation, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	if !validation.IsValidUUID(cafeID) {
		return nil, errs.New(errs.CodeInvalidRequest, "cafe_id (UUID string) required")
	}

	row, found, err := s.repo.RecordNavigation(ctx, userID, cafeID)
	if err != nil {
		return nil, err
	}
	if !found || row == nil {
		return nil, errs.New(errs.CodeNotFound, "cafe not found")
	}

	return &dto.RecordedNavigation{
		ID:        row.ID,
		Resolved:  row.Resolved,
		CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339Nano),
	}, nil
}

// NextPrompt returns the caller's next eligible return-visit prompt, or { prompt: nil } for guests / empty queue.
func (s *serviceImpl) NextPrompt(ctx context.Context, userID string) (*dto.NavPromptResponse, error) {
	// Guests skip DB entirely (BRAWUKA-818).
	if userID == "" || !validation.IsValidUUID(userID) {
		return &dto.NavPromptResponse{Prompt: nil}, nil
	}

	row, found, err := s.repo.NextNavigationPrompt(ctx, userID, promptParamsFromConfig())
	if err != nil {
		return nil, err
	}
	if !found || row == nil {
		return &dto.NavPromptResponse{Prompt: nil}, nil
	}

	return &dto.NavPromptResponse{
		Prompt: &dto.NavPromptItem{
			ID:        row.ID,
			CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339Nano),
			Cafe: dto.NavPromptCafe{
				ID:    row.CafeID,
				Name:  row.CafeName,
				Cover: row.CafeCover,
			},
		},
	}, nil
}

// Resolve records the user's answer ("visited" | "wont_go" | "not_yet") across the cafe's unresolved stack.
// Idempotent: a repeat answer on an already-resolved navigation returns its stored outcome.
func (s *serviceImpl) Resolve(
	ctx context.Context,
	userID, navID, outcome string,
) (*dto.ResolveNavigationResponse, error) {
	if !validation.IsValidUUID(userID) {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	if !validation.IsValidUUID(navID) {
		return nil, errs.New(errs.CodeInvalidRequest, "navigation id must be a UUID")
	}
	if outcome != OutcomeVisited && outcome != OutcomeWontGo && outcome != OutcomeNotYet {
		return nil, errs.New(errs.CodeInvalidRequest, "outcome must be one of: visited, wont_go, not_yet")
	}

	var (
		affected int64
		err      error
	)
	if outcome == OutcomeNotYet {
		affected, err = s.repo.DeferNavigationStack(ctx, userID, navID, promptParamsFromConfig().MaxReasks)
	} else {
		affected, err = s.repo.ResolveNavigationStack(ctx, userID, navID, outcome)
	}
	if err != nil {
		return nil, err
	}
	if affected > 0 {
		return &dto.ResolveNavigationResponse{Outcome: outcome}, nil
	}

	stored, found, err := s.repo.GetNavigationOutcome(ctx, userID, navID)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errs.New(errs.CodeNotFound, "navigation not found")
	}
	resolvedOutcome := outcome
	if stored != nil && *stored != "" {
		resolvedOutcome = *stored
	}
	return &dto.ResolveNavigationResponse{Outcome: resolvedOutcome}, nil
}
