package checkins

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/dto"
)

func TestFeedCursorCodec(t *testing.T) {
	t.Parallel()

	const (
		checkinID = "44444444-4444-4444-8444-444444444444"
		runID     = "88888888-8888-4888-8888-888888888888"
		ts        = "2026-01-15T12:34:56.123456Z"
	)
	likes := 7
	score := 4.25

	newestTok, err := EncodeFeedCursor(FeedCursorPayload{
		V: 1, Mode: dto.CheckInFeedModeNewest, VisitedAt: ts, ID: checkinID,
	})
	require.NoError(t, err)
	decodedNewest, err := DecodeFeedCursor(newestTok, dto.CheckInFeedModeNewest)
	require.NoError(t, err)
	assert.Equal(t, 1, decodedNewest.Version)
	assert.Equal(t, checkinID, decodedNewest.ID)

	// Mode mismatch fails.
	_, err = DecodeFeedCursor(newestTok, dto.CheckInFeedModeHelpful)
	require.Error(t, err)

	// Helpful v1 round-trip.
	helpfulV1, err := EncodeFeedCursor(FeedCursorPayload{
		V: 1, Mode: dto.CheckInFeedModeHelpful, Likes: &likes, VisitedAt: ts, ID: checkinID,
	})
	require.NoError(t, err)
	decodedV1, err := DecodeFeedCursor(helpfulV1, dto.CheckInFeedModeHelpful)
	require.NoError(t, err)
	require.NotNil(t, decodedV1.Likes)
	assert.Equal(t, 7, *decodedV1.Likes)

	// Helpful v2 round-trip.
	helpfulV2, err := EncodeFeedCursor(FeedCursorPayload{
		V: 2, Mode: dto.CheckInFeedModeHelpful, Run: runID, Score: &score, VisitedAt: ts, ID: checkinID,
	})
	require.NoError(t, err)
	decodedV2, err := DecodeFeedCursor(helpfulV2, dto.CheckInFeedModeHelpful)
	require.NoError(t, err)
	assert.Equal(t, 2, decodedV2.Version)
	assert.Equal(t, runID, decodedV2.Run)
	assert.InDelta(t, 4.25, decodedV2.Score, 1e-9)

	// Bad base64 rejected.
	_, err = DecodeFeedCursor("!!!not-base64!!!", dto.CheckInFeedModeNewest)
	require.Error(t, err)

	// Tampered JSON payload (invalid UUID / missing fields) rejected.
	tampered := base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"mode":"newest","visited_at":"` + ts + `","id":"not-a-uuid"}`))
	_, err = DecodeFeedCursor(tampered, dto.CheckInFeedModeNewest)
	require.Error(t, err)

	// Unknown cursor version rejected.
	badVer := base64.RawURLEncoding.EncodeToString([]byte(`{"v":99,"mode":"newest","visited_at":"` + ts + `","id":"` + checkinID + `"}`))
	_, err = DecodeFeedCursor(badVer, dto.CheckInFeedModeNewest)
	require.Error(t, err)
}
