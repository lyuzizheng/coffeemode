package onboarding

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"

	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	serviceonboarding "coffeemode-api/service/onboarding"
)

type stubOnboardingSvc struct {
	resp *dto.OnboardingLocateResponse
}

func (s *stubOnboardingSvc) Locate(_ context.Context, _ string, _, _ float64) (*dto.OnboardingLocateResponse, error) {
	return s.resp, nil
}

func TestOnboardingLocateHandler(t *testing.T) {
	orig := serviceonboarding.GetService()
	t.Cleanup(func() { serviceonboarding.SetService(orig) })

	serviceonboarding.SetService(&stubOnboardingSvc{
		resp: &dto.OnboardingLocateResponse{
			InCoverage: true,
			City:       &dto.ResolvedCity{ID: "tokyo", Name: "Tokyo", NameZh: "东京", TZ: "Asia/Tokyo"},
		},
	})

	t.Run("invalid JSON returns 400 invalid_body", func(t *testing.T) {
		c := app.NewContext(0)
		c.Request.SetBodyString(`not-json`)
		handlercore.WrapCustomHandler(Locate)(context.Background(), c)
		assert.Equal(t, http.StatusBadRequest, c.Response.StatusCode())
		assert.Contains(t, string(c.Response.Body()), `"invalid_body"`)
	})

	t.Run("out of range lat returns 400 invalid_location", func(t *testing.T) {
		c := app.NewContext(0)
		c.Request.SetBodyString(`{"lat":100,"lng":10}`)
		handlercore.WrapCustomHandler(Locate)(context.Background(), c)
		assert.Equal(t, http.StatusBadRequest, c.Response.StatusCode())
		assert.Contains(t, string(c.Response.Body()), `"invalid_location"`)
	})

	t.Run("valid body returns 200", func(t *testing.T) {
		c := app.NewContext(0)
		c.Request.SetBodyString(`{"lat":35.6762,"lng":139.6503}`)
		handlercore.WrapCustomHandler(Locate)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Contains(t, string(c.Response.Body()), `"inCoverage":true`)
	})
}
