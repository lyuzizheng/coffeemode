package navigations

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route/param"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	servicenav "coffeemode-api/service/navigations"
	"coffeemode-api/util"
)

type stubNavService struct {
	recordResp  *dto.RecordedNavigation
	promptResp  *dto.NavPromptResponse
	resolveResp *dto.ResolveNavigationResponse
}

func (s *stubNavService) Record(_ context.Context, _, _ string) (*dto.RecordedNavigation, error) {
	return s.recordResp, nil
}

func (s *stubNavService) NextPrompt(_ context.Context, _ string) (*dto.NavPromptResponse, error) {
	return s.promptResp, nil
}

func (s *stubNavService) Resolve(_ context.Context, _, _, _ string) (*dto.ResolveNavigationResponse, error) {
	return s.resolveResp, nil
}

func TestNavigationsHandlers(t *testing.T) {
	orig := servicenav.GetService()
	t.Cleanup(func() { servicenav.SetService(orig) })

	servicenav.SetService(&stubNavService{
		recordResp:  &dto.RecordedNavigation{ID: "33333333-3333-4333-8333-333333333333", Resolved: false},
		promptResp:  &dto.NavPromptResponse{Prompt: nil},
		resolveResp: &dto.ResolveNavigationResponse{Outcome: "visited"},
	})

	t.Run("POST /api/navigations returns 201", func(t *testing.T) {
		c := app.NewContext(0)
		util.CtxSetAuthContext(c, &util.AuthContext{UserID: "11111111-1111-4111-8111-111111111111"})
		c.Request.SetBodyString(`{"cafe_id":"22222222-2222-4222-8222-222222222222"}`)
		handlercore.WrapCreatedHandler(Record)(context.Background(), c)
		assert.Equal(t, http.StatusCreated, c.Response.StatusCode())
	})

	t.Run("GET /api/navigations/prompt guest returns null", func(t *testing.T) {
		c := app.NewContext(0)
		handlercore.WrapCustomHandler(NextPrompt)(context.Background(), c)
		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Contains(t, string(c.Response.Body()), `"prompt":null`)
	})

	t.Run("POST /api/navigations/:id/resolve validates UUID before body", func(t *testing.T) {
		c := app.NewContext(0)
		util.CtxSetAuthContext(c, &util.AuthContext{UserID: "11111111-1111-4111-8111-111111111111"})
		c.Params = param.Params{{Key: "id", Value: "bad-id"}}
		handlercore.WrapCustomHandler(Resolve)(context.Background(), c)
		assert.Equal(t, http.StatusBadRequest, c.Response.StatusCode())
		assert.Contains(t, string(c.Response.Body()), `"invalid_request"`)
	})

	t.Run("POST /api/navigations/:id/resolve returns 200", func(t *testing.T) {
		c := app.NewContext(0)
		util.CtxSetAuthContext(c, &util.AuthContext{UserID: "11111111-1111-4111-8111-111111111111"})
		c.Params = param.Params{{Key: "id", Value: "33333333-3333-4333-8333-333333333333"}}
		c.Request.SetBodyString(`{"outcome":"visited"}`)
		handlercore.WrapCustomHandler(Resolve)(context.Background(), c)
		require.Equal(t, http.StatusOK, c.Response.StatusCode())
		assert.Contains(t, string(c.Response.Body()), `"outcome":"visited"`)
	})
}
