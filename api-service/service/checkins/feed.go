package checkins

import (
	"context"
	"errors"
	"time"

	"coffeemode-api/common/errs"
	dalcheckins "coffeemode-api/dal/checkins"
	"coffeemode-api/dto"
	"coffeemode-api/util/validation"
)

func (s *serviceImpl) ListPublicFeed(
	ctx context.Context,
	cafeID string,
	mode dto.CheckInFeedMode,
	rawCursor, viewerID string,
) (*dto.CheckInFeedPage, error) {
	if !validation.IsValidUUID(cafeID) {
		return nil, errs.NewValidationError("id must be a UUID")
	}
	if mode == "" {
		mode = dto.CheckInFeedModeNewest
	}
	if mode != dto.CheckInFeedModeNewest && mode != dto.CheckInFeedModeHelpful {
		return nil, errs.NewValidationError("mode must be one of: newest, helpful")
	}

	var cursor *dalcheckins.FeedCursor
	if rawCursor != "" {
		var err error
		cursor, err = DecodeFeedCursor(rawCursor, mode)
		if err != nil {
			return nil, err
		}
	}

	exists, err := s.repo.CafeExists(ctx, cafeID, viewerID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errs.NewNotFoundError("cafe")
	}

	pageSize := feedPageSize()
	rows, runID, err := s.queryFeedRows(ctx, cafeID, mode, viewerID, cursor, pageSize)
	if err != nil {
		return nil, err
	}
	return buildFeedPage(rows, mode, runID, viewerID, pageSize)
}

func (s *serviceImpl) queryFeedRows(
	ctx context.Context,
	cafeID string,
	mode dto.CheckInFeedMode,
	viewerID string,
	cursor *dalcheckins.FeedCursor,
	pageSize int,
) ([]dalcheckins.FeedRow, string, error) {
	if mode == dto.CheckInFeedModeNewest {
		rows, err := s.repo.QueryNewestFeedPage(ctx, cafeID, viewerID, cursor, pageSize)
		return rows, "", err
	}
	res, err := s.repo.QueryHelpfulFeedPage(ctx, cafeID, viewerID, cursor, pageSize)
	if err != nil {
		if errors.Is(err, dalcheckins.ErrCursorVersionExpired) {
			return nil, "", errs.New(errs.CodeCursorVersionExpired, "snapshot version expired; restart from page one")
		}
		return nil, "", err
	}
	if res == nil {
		return []dalcheckins.FeedRow{}, "", nil
	}
	return res.Rows, res.RunID, nil
}

func buildFeedPage(
	rows []dalcheckins.FeedRow,
	mode dto.CheckInFeedMode,
	runID, viewerID string,
	pageSize int,
) (*dto.CheckInFeedPage, error) {
	hasMore := len(rows) > pageSize
	pageRows := rows
	if hasMore {
		pageRows = rows[:pageSize]
	}

	items := make([]dto.PublicCheckIn, 0, len(pageRows))
	for _, row := range pageRows {
		items = append(items, dto.PublicCheckIn{
			ID:            row.ID,
			Scores:        decodeScores(row.Scores),
			MaxStay:       row.MaxStay,
			Note:          row.Note,
			Photos:        decodePublicPhotos(row.Photos),
			LikesCount:    row.LikesCount,
			LikedByViewer: viewerID != "" && row.LikedByViewer,
			OwnedByViewer: viewerID != "" && row.OwnedByViewer,
			VisitedAt:     row.VisitedAt.UTC().Format(time.RFC3339Nano),
			Author:        buildPublicAuthor(row.AuthorHandle, row.AuthorDisplayName, row.AuthorAvatarURL),
		})
	}

	var nextCursor *string
	if hasMore && len(pageRows) > 0 {
		encoded, err := encodeNextFeedCursor(mode, runID, pageRows[len(pageRows)-1])
		if err != nil {
			return nil, err
		}
		nextCursor = &encoded
	}
	return &dto.CheckInFeedPage{
		Checkins:   items,
		NextCursor: nextCursor,
	}, nil
}

func encodeNextFeedCursor(mode dto.CheckInFeedMode, runID string, last dalcheckins.FeedRow) (string, error) {
	if mode == dto.CheckInFeedModeHelpful && runID != "" {
		score := 0.0
		if last.SnapshotScore != nil {
			score = *last.SnapshotScore
		}
		return EncodeFeedCursor(FeedCursorPayload{
			V:         2,
			Mode:      dto.CheckInFeedModeHelpful,
			Run:       runID,
			Score:     &score,
			VisitedAt: last.CursorVisitedAt,
			ID:        last.ID,
		})
	}
	var likesPtr *int
	if mode == dto.CheckInFeedModeHelpful {
		v := last.LikesCount
		likesPtr = &v
	}
	return EncodeFeedCursor(FeedCursorPayload{
		V:         1,
		Mode:      mode,
		Likes:     likesPtr,
		VisitedAt: last.CursorVisitedAt,
		ID:        last.ID,
	})
}
