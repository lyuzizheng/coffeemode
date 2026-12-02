package profile

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	serviceprofile "coffeemode-api/service/profile"
	"coffeemode-api/util"
)

type stubProfileService struct {
	serviceprofile.Service
	deleteResp *dto.DeleteAccountResponse
	exportResp *dto.ProfileExportBundle
}

func (s *stubProfileService) DeleteAccount(_ context.Context, _ string) (*dto.DeleteAccountResponse, error) {
	return s.deleteResp, nil
}

func (s *stubProfileService) GetExport(_ context.Context, _ string) (*dto.ProfileExportBundle, error) {
	return s.exportResp, nil
}

func TestDeleteAccountExpiresCookies(t *testing.T) {
	orig := serviceprofile.GetService()
	t.Cleanup(func() { serviceprofile.SetService(orig) })

	serviceprofile.SetService(&stubProfileService{
		deleteResp: &dto.DeleteAccountResponse{OK: true, CheckinsRemoved: 2, CafesTransferred: 1},
	})

	c := app.NewContext(0)
	util.CtxSetAuthContext(c, &util.AuthContext{UserID: "11111111-1111-4111-8111-111111111111"})
	c.Request.Header.Set("Cookie", "__Secure-cm_auth.session_token=tok; cm_viewer=v1")
	c.Request.Header.Set("X-Forwarded-Proto", "https")

	handlercore.WrapCustomHandler(Delete)(context.Background(), c)
	require.Equal(t, http.StatusOK, c.Response.StatusCode())

	var cookies []string
	c.Response.Header.VisitAllCookie(func(_, value []byte) {
		cookies = append(cookies, string(value))
	})
	require.Len(t, cookies, 2)
	assert.Contains(t, cookies[0], "__Secure-cm_auth.session_token=")
	assert.Contains(t, cookies[0], "Max-Age=0")
	assert.Contains(t, cookies[0], "Secure")
	assert.Contains(t, cookies[1], "cm_viewer=")
	assert.Contains(t, cookies[1], "Max-Age=0")
}

func TestExportSetsAttachmentAndNoStore(t *testing.T) {
	orig := serviceprofile.GetService()
	t.Cleanup(func() { serviceprofile.SetService(orig) })

	serviceprofile.SetService(&stubProfileService{
		exportResp: &dto.ProfileExportBundle{
			ExportedAt: "2026-05-01T00:00:00Z",
			Checkins:   []dto.ExportCheckIn{},
		},
	})

	c := app.NewContext(0)
	util.CtxSetAuthContext(c, &util.AuthContext{UserID: "11111111-1111-4111-8111-111111111111"})
	Export(context.Background(), c)

	require.Equal(t, http.StatusOK, c.Response.StatusCode())
	assert.Contains(t, string(c.Response.Header.Peek("Content-Disposition")), `attachment; filename="cafemood-export-`)
	assert.Equal(t, "no-store", string(c.Response.Header.Peek("Cache-Control")))
}
