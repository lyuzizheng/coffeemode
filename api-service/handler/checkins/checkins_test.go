package checkins_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	handlercheckins "coffeemode-api/handler/checkins"
	servicecheckins "coffeemode-api/service/checkins"
	"coffeemode-api/util"
)

const (
	hUserID    = "11111111-1111-4111-8111-111111111111"
	hCafeID    = "33333333-3333-4333-8333-333333333333"
	hCheckinID = "44444444-4444-4444-8444-444444444444"
)

type stubCheckinsService struct {
	createResp *servicecheckins.CreateCheckInResult
	lastResp   *dto.LastCheckInResponse
	updateResp *dto.CheckInMutationResponse
	deleteResp *dto.CheckInMutationResponse
	likeResp   *dto.ToggleCheckInLikeResponse
	feedResp   *dto.CheckInFeedPage
	err        error

	lastMode   dto.CheckInFeedMode
	lastCursor string
	lastViewer string
}

func (s *stubCheckinsService) Create(_ context.Context, _ string, _ *servicecheckins.CreateCheckInInput) (*servicecheckins.CreateCheckInResult, error) {
	return s.createResp, s.err
}
func (s *stubCheckinsService) GetLastForCafe(_ context.Context, _, _ string) (*dto.LastCheckInResponse, error) {
	return s.lastResp, s.err
}
func (s *stubCheckinsService) Update(_ context.Context, _, _ string, _ *servicecheckins.UpdateCheckInInput) (*dto.CheckInMutationResponse, error) {
	return s.updateResp, s.err
}
func (s *stubCheckinsService) SoftDelete(_ context.Context, _, _ string) (*dto.CheckInMutationResponse, error) {
	return s.deleteResp, s.err
}
func (s *stubCheckinsService) ToggleLike(_ context.Context, _, _ string) (*dto.ToggleCheckInLikeResponse, error) {
	return s.likeResp, s.err
}
func (s *stubCheckinsService) ListPublicFeed(
	_ context.Context, _ string, mode dto.CheckInFeedMode, rawCursor, viewerID string,
) (*dto.CheckInFeedPage, error) {
	s.lastMode = mode
	s.lastCursor = rawCursor
	s.lastViewer = viewerID
	return s.feedResp, s.err
}

func setupTestHertz(injectAuth bool) *server.Hertz {
	h := server.Default()
	authMW := func(ctx context.Context, c *app.RequestContext) {
		if injectAuth {
			util.CtxSetAuthContext(c, &util.AuthContext{UserID: hUserID})
		}
		c.Next(ctx)
	}
	checkins := h.Group("/api/checkins")
	checkins.POST("", authMW, handlercheckins.Create)
	checkins.GET("/last", authMW, handlercore.WrapCustomHandler(handlercheckins.GetLast))
	checkins.PATCH("/:id", authMW, handlercore.WrapCustomHandler(handlercheckins.Update))
	checkins.DELETE("/:id", authMW, handlercore.WrapCustomHandler(handlercheckins.Delete))
	checkins.POST("/:id/like", authMW, handlercore.WrapCustomHandler(handlercheckins.ToggleLike))

	h.GET("/api/cafes/:id/checkins", authMW, handlercore.WrapCustomHandler(handlercheckins.ListForCafe))
	return h
}

func TestCheckInsHandlers_CreateIdempotencyStatuses(t *testing.T) {
	h := setupTestHertz(true)
	body := `{"cafe_id":"` + hCafeID + `","scores":{"wifi":85}}`

	t.Run("fresh creation returns 201", func(t *testing.T) {
		handlercheckins.SetService(&stubCheckinsService{
			createResp: &servicecheckins.CreateCheckInResult{CheckinID: hCheckinID, Deduped: false},
		})
		t.Cleanup(func() { handlercheckins.SetService(nil) })

		w := ut.PerformRequest(h.Engine, http.MethodPost, "/api/checkins",
			&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
		)
		assert.Equal(t, http.StatusCreated, w.Code)
		var resp dto.CreateCheckInResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, hCheckinID, resp.CheckinID)
	})

	t.Run("deduped replay returns 200", func(t *testing.T) {
		handlercheckins.SetService(&stubCheckinsService{
			createResp: &servicecheckins.CreateCheckInResult{CheckinID: hCheckinID, Deduped: true},
		})
		t.Cleanup(func() { handlercheckins.SetService(nil) })

		w := ut.PerformRequest(h.Engine, http.MethodPost, "/api/checkins",
			&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
		)
		assert.Equal(t, http.StatusOK, w.Code)
		var resp dto.CreateCheckInResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, hCheckinID, resp.CheckinID)
	})
}

func TestCheckInsHandlers_CRUDLikesAndFeed(t *testing.T) {
	h := setupTestHertz(true)

	t.Run("GET /api/checkins/last returns checkin and revisit window", func(t *testing.T) {
		handlercheckins.SetService(&stubCheckinsService{
			lastResp: &dto.LastCheckInResponse{
				Checkin:            &dto.LastCheckIn{ID: hCheckinID, Photos: []dto.PublicStoredImage{}},
				RevisitWindowHours: 24,
			},
		})
		t.Cleanup(func() { handlercheckins.SetService(nil) })

		w := ut.PerformRequest(h.Engine, http.MethodGet, "/api/checkins/last?cafe_id="+hCafeID, nil)
		assert.Equal(t, http.StatusOK, w.Code)
		var resp dto.LastCheckInResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.NotNil(t, resp.Checkin)
		assert.Equal(t, hCheckinID, resp.Checkin.ID)
		assert.Equal(t, 24, resp.RevisitWindowHours)
	})

	t.Run("PATCH /api/checkins/:id returns 200 cafe_id", func(t *testing.T) {
		handlercheckins.SetService(&stubCheckinsService{
			updateResp: &dto.CheckInMutationResponse{CafeID: hCafeID},
		})
		t.Cleanup(func() { handlercheckins.SetService(nil) })

		patchBody := `{"note":"updated"}`
		w := ut.PerformRequest(h.Engine, http.MethodPatch, "/api/checkins/"+hCheckinID,
			&ut.Body{Body: bytes.NewBufferString(patchBody), Len: len(patchBody)},
			ut.Header{Key: "Content-Type", Value: "application/json"},
		)
		assert.Equal(t, http.StatusOK, w.Code)
		var resp dto.CheckInMutationResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, hCafeID, resp.CafeID)
	})

	t.Run("DELETE /api/checkins/:id returns 200 cafe_id", func(t *testing.T) {
		handlercheckins.SetService(&stubCheckinsService{
			deleteResp: &dto.CheckInMutationResponse{CafeID: hCafeID},
		})
		t.Cleanup(func() { handlercheckins.SetService(nil) })

		w := ut.PerformRequest(h.Engine, http.MethodDelete, "/api/checkins/"+hCheckinID, nil)
		assert.Equal(t, http.StatusOK, w.Code)
	})

	t.Run("POST /api/checkins/:id/like maps self_like_forbidden to 403", func(t *testing.T) {
		handlercheckins.SetService(&stubCheckinsService{
			err: errs.New(errs.CodeSelfLikeForbidden, "you cannot like your own check-in"),
		})
		t.Cleanup(func() { handlercheckins.SetService(nil) })

		w := ut.PerformRequest(h.Engine, http.MethodPost, "/api/checkins/"+hCheckinID+"/like", nil)
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), `"error":"self_like_forbidden"`)
	})

	t.Run("GET /api/cafes/:id/checkins defaults mode to newest and maps 410 expired cursor", func(t *testing.T) {
		stub := &stubCheckinsService{
			feedResp: &dto.CheckInFeedPage{Checkins: []dto.PublicCheckIn{}},
		}
		handlercheckins.SetService(stub)
		t.Cleanup(func() { handlercheckins.SetService(nil) })

		w := ut.PerformRequest(h.Engine, http.MethodGet, "/api/cafes/"+hCafeID+"/checkins", nil)
		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, dto.CheckInFeedModeNewest, stub.lastMode)
		assert.Equal(t, hUserID, stub.lastViewer)

		stub.err = errs.New(errs.CodeCursorVersionExpired, "snapshot version expired; restart from page one")
		wExp := ut.PerformRequest(h.Engine, http.MethodGet, "/api/cafes/"+hCafeID+"/checkins?mode=helpful&cursor=abc", nil)
		assert.Equal(t, http.StatusGone, wExp.Code)
		assert.Contains(t, wExp.Body.String(), `"error":"cursor_version_expired"`)
	})
}
