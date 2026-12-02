// Package images implements image upload presigning, pure-Go WebP 3-variant
// processing, transactional photo provisioning, rollback compensation,
// post-commit attach re-stamping, and unreferenced photo cleanup.
package images

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // register JPEG decoder
	_ "image/png"  // register PNG decoder
	"io"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/HugoSmits86/nativewebp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // register pure-Go WebP decoder

	"coffeemode-api/config"
	"coffeemode-api/integration/imageservice"
	"coffeemode-api/util/async"
)

const (
	// MaxUploadBytes is the hard upload size cap (10 MiB), matching web/shared/images/constants.ts.
	MaxUploadBytes int64 = 10 * 1024 * 1024
	// MaxInputPixels bounds decompression surface to 8192x8192 (~67 MP).
	MaxInputPixels = 67_108_864

	defaultMaxOriginalDimension = 4096
	defaultDownloadSlackBytes   = 524288
	defaultR2DownloadTimeout    = 30 * time.Second
	defaultR2UploadTimeout      = 30 * time.Second

	cardWidth       = 400
	cardHeight      = 300
	thumbnailWidth  = 200
	thumbnailHeight = 200
)

var (
	// ErrDownloadFailed indicates downloading the staged/published original from R2 failed.
	ErrDownloadFailed = errors.New("failed to download original image")
	// ErrDownloadCapExceeded indicates the downloaded original exceeded the hard byte cap.
	ErrDownloadCapExceeded = errors.New("original image exceeds download cap")
	// ErrUploadFailed indicates uploading a processed variant to R2 failed.
	ErrUploadFailed = errors.New("failed to upload image variant")
	// ErrDecodeFailed indicates decoding or validating input image dimensions failed.
	ErrDecodeFailed = errors.New("failed to decode image")
	// ErrEncodeFailed indicates encoding a WebP variant failed.
	ErrEncodeFailed = errors.New("failed to encode webp image")
)

// ProcessedImage carries the processed image metadata and public URLs.
type ProcessedImage struct {
	ImageUUID  string
	PublicURLs imageservice.VariantURLs
	Width      int
	Height     int
}

// Processor downloads, decodes, resizes, encodes to WebP, and uploads image variants.
type Processor interface {
	ProcessImage(ctx context.Context, imageUUID string, urls *imageservice.CompleteResponse) (*ProcessedImage, error)
	RestampOriginal(ctx context.Context, attachURLs *imageservice.CompleteResponse) error
}

type processorImpl struct {
	downloadClient *http.Client
	uploadClient   *http.Client
}

// NewProcessor constructs a pure-Go WebP image Processor.
func NewProcessor(downloadClient, uploadClient *http.Client) Processor {
	dl := downloadClient
	if dl == nil {
		dl = &http.Client{Timeout: r2DownloadTimeout()}
	}
	ul := uploadClient
	if ul == nil {
		ul = &http.Client{Timeout: r2UploadTimeout()}
	}
	return &processorImpl{
		downloadClient: dl,
		uploadClient:   ul,
	}
}

func (p *processorImpl) ProcessImage(
	ctx context.Context,
	imageUUID string,
	urls *imageservice.CompleteResponse,
) (*ProcessedImage, error) {
	rawOriginal, err := p.fetchOriginal(ctx, urls.Original)
	if err != nil {
		return nil, err
	}

	srcImg, err := decodeImage(rawOriginal)
	if err != nil {
		return nil, err
	}

	maxDim := maxOriginalDimension()
	cappedImg := resizeInside(srcImg, maxDim, maxDim, true)
	cardImg := resizeCover(srcImg, cardWidth, cardHeight)
	thumbImg := resizeCover(srcImg, thumbnailWidth, thumbnailHeight)

	cappedBytes, err := encodeWebP(cappedImg)
	if err != nil {
		return nil, err
	}
	cardBytes, err := encodeWebP(cardImg)
	if err != nil {
		return nil, err
	}
	thumbBytes, err := encodeWebP(thumbImg)
	if err != nil {
		return nil, err
	}

	if err := p.uploadVariantsConcurrently(ctx, urls, cappedBytes, cardBytes, thumbBytes); err != nil {
		return nil, err
	}

	bounds := cappedImg.Bounds()
	return &ProcessedImage{
		ImageUUID:  imageUUID,
		PublicURLs: urls.PublicURLs,
		Width:      bounds.Dx(),
		Height:     bounds.Dy(),
	}, nil
}

func (p *processorImpl) RestampOriginal(ctx context.Context, attachURLs *imageservice.CompleteResponse) error {
	rawOriginal, err := p.fetchOriginal(ctx, attachURLs.Original)
	if err != nil {
		return err
	}
	return p.uploadVariant(ctx, attachURLs.OriginalPut, rawOriginal)
}

func (p *processorImpl) uploadVariantsConcurrently(
	ctx context.Context,
	urls *imageservice.CompleteResponse,
	cappedBytes, cardBytes, thumbBytes []byte,
) error {
	type uploadJob struct {
		name   string
		target imageservice.PresignedURL
		data   []byte
	}
	jobs := []uploadJob{
		{name: "images.upload.original", target: urls.OriginalPut, data: cappedBytes},
		{name: "images.upload.card", target: urls.Card, data: cardBytes},
		{name: "images.upload.thumbnail", target: urls.Thumbnail, data: thumbBytes},
	}

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	for _, job := range jobs {
		wg.Add(1)
		j := job
		async.Go(ctx, j.name, func(taskCtx context.Context) {
			defer wg.Done()
			if err := p.uploadVariant(taskCtx, j.target, j.data); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return firstErr
}

func (p *processorImpl) fetchOriginal(ctx context.Context, original imageservice.PresignedURL) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, original.URL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	for k, v := range original.Headers {
		req.Header.Set(k, v)
	}

	resp, err := p.downloadClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) //nolint:errcheck // best-effort drain
		_ = resp.Body.Close()                                       //nolint:errcheck // best-effort close
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("%w: status %d", ErrDownloadFailed, resp.StatusCode)
	}

	capBytes := maxOriginalDownloadBytes()
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		if declared, parseErr := strconv.ParseInt(cl, 10, 64); parseErr == nil && declared > capBytes {
			return nil, fmt.Errorf("%w: %d bytes", ErrDownloadCapExceeded, capBytes)
		}
	}

	limited := io.LimitReader(resp.Body, capBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDownloadFailed, err)
	}
	if int64(len(data)) > capBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrDownloadCapExceeded, capBytes)
	}
	return data, nil
}

func (p *processorImpl) uploadVariant(ctx context.Context, variant imageservice.PresignedURL, data []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, variant.URL, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUploadFailed, err)
	}
	req.ContentLength = int64(len(data))
	for k, v := range variant.Headers {
		req.Header.Set(k, v)
	}

	resp, err := p.uploadClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUploadFailed, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) //nolint:errcheck // best-effort drain
		_ = resp.Body.Close()                                       //nolint:errcheck // best-effort close
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%w: status %d", ErrUploadFailed, resp.StatusCode)
	}
	return nil
}

func decodeImage(data []byte) (image.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > MaxInputPixels {
		return nil, fmt.Errorf("%w: dimensions %dx%d exceed pixel limit", ErrDecodeFailed, cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecodeFailed, err)
	}
	return img, nil
}

func resizeInside(src image.Image, maxW, maxH int, withoutEnlargement bool) image.Image {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return src
	}
	if withoutEnlargement && srcW <= maxW && srcH <= maxH {
		return src
	}

	scaleW := float64(maxW) / float64(srcW)
	scaleH := float64(maxH) / float64(srcH)
	scale := math.Min(scaleW, scaleH)
	if withoutEnlargement && scale >= 1.0 {
		return src
	}

	dstW := max(1, int(math.Round(float64(srcW)*scale)))
	dstH := max(1, int(math.Round(float64(srcH)*scale)))
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	return dst
}

func resizeCover(src image.Image, dstW, dstH int) image.Image {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	}

	srcRatio := float64(srcW) / float64(srcH)
	dstRatio := float64(dstW) / float64(dstH)

	cropRect := b
	if srcRatio > dstRatio {
		newW := max(1, int(math.Round(float64(srcH)*dstRatio)))
		offsetX := (srcW - newW) / 2
		cropRect = image.Rect(b.Min.X+offsetX, b.Min.Y, b.Min.X+offsetX+newW, b.Max.Y)
	} else if srcRatio < dstRatio {
		newH := max(1, int(math.Round(float64(srcW)/dstRatio)))
		offsetY := (srcH - newH) / 2
		cropRect = image.Rect(b.Min.X, b.Min.Y+offsetY, b.Max.X, b.Min.Y+offsetY+newH)
	}

	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, cropRect, draw.Over, nil)
	return dst
}

func encodeWebP(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := nativewebp.Encode(&buf, img, nil); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEncodeFailed, err)
	}
	return buf.Bytes(), nil
}

func maxOriginalDownloadBytes() int64 {
	slack := int64(defaultDownloadSlackBytes)
	if config.ProductConfig != nil && config.ProductConfig.Images.DownloadSlackBytes > 0 {
		slack = int64(config.ProductConfig.Images.DownloadSlackBytes)
	}
	return MaxUploadBytes + slack
}

func maxOriginalDimension() int {
	if config.ProductConfig != nil && config.ProductConfig.Images.MaxOriginalDimension > 0 {
		return config.ProductConfig.Images.MaxOriginalDimension
	}
	return defaultMaxOriginalDimension
}

func r2DownloadTimeout() time.Duration {
	if config.ProductConfig != nil && config.ProductConfig.Images.R2DownloadTimeoutMs > 0 {
		return time.Duration(config.ProductConfig.Images.R2DownloadTimeoutMs) * time.Millisecond
	}
	return defaultR2DownloadTimeout
}

func r2UploadTimeout() time.Duration {
	if config.ProductConfig != nil && config.ProductConfig.Images.R2UploadTimeoutMs > 0 {
		return time.Duration(config.ProductConfig.Images.R2UploadTimeoutMs) * time.Millisecond
	}
	return defaultR2UploadTimeout
}
