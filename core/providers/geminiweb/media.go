package geminiweb

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/providers/geminiweb/internal/gemini"
	providerUtils "github.com/maximhq/bifrost/core/providers/utils"
	schemas "github.com/maximhq/bifrost/core/schemas"
)

// ImageGeneration generates images via Gemini Web (Imagen / Nano Banana) using
// Temporary chat mode and downloads the resulting image bytes via DownloadMedia.
func (provider *GeminiWebProvider) ImageGeneration(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostImageGenerationRequest,
) (*schemas.BifrostImageGenerationResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.GeminiWeb, provider.customProviderConfig, schemas.ImageGenerationRequest); err != nil {
		return nil, err
	}
	if request == nil || request.Input == nil || strings.TrimSpace(request.Input.Prompt) == "" {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     schemas.Ptr(http.StatusBadRequest),
			Error:          &schemas.ErrorField{Message: "prompt is required for image generation"},
		}
	}

	startTime := time.Now()
	client, err := provider.manager.getClient(key)
	if err != nil {
		return nil, toBifrostError(err, schemas.ImageGenerationRequest, request.Model)
	}

	modelInfo, err := provider.manager.resolveModel(ctx, client, request.Model)
	if err != nil {
		return nil, toBifrostError(err, schemas.ImageGenerationRequest, request.Model)
	}

	promptText := buildImagePrompt(request.Input.Prompt, request.Params)
	opts := gemini.StreamOptions{
		Model:           modelInfo,
		ThinkingLevel:   1,
		Temporary:       true,
		Language:        "en",
		ProtocolMode:    "web",
		PersonalContext: "off",
		NoFrameTimeout:  defaultNoFrameTimeout,
	}

	var lastFrame gemini.Frame
	upstream, err := client.StreamGenerateLive(ctx, promptText, opts, func(update *gemini.LineParseResult) error {
		for _, f := range update.Frames {
			lastFrame = f
		}
		return nil
	})
	if err != nil {
		return nil, toBifrostError(err, schemas.ImageGenerationRequest, request.Model)
	}
	if upstream != nil && upstream.Status != http.StatusOK {
		return nil, toBifrostError(fmt.Errorf("upstream HTTP %d during image generation", upstream.Status), schemas.ImageGenerationRequest, request.Model)
	}
	if len(lastFrame.GeneratedImages) == 0 {
		msg := strings.TrimSpace(lastFrame.Text)
		if msg == "" {
			msg = "gemini-web did not return any generated image"
		}
		return nil, toBifrostError(fmt.Errorf("%s", msg), schemas.ImageGenerationRequest, request.Model)
	}

	dataList := make([]schemas.ImageData, 0, len(lastFrame.GeneratedImages))
	var firstSize string
	var firstFormat string
	for idx, img := range lastFrame.GeneratedImages {
		rawURL := img.DownloadURL
		if rawURL == "" {
			rawURL = img.URL
		}
		imgBytes, ct, dlErr := client.DownloadMedia(ctx, rawURL, img.URL)
		if dlErr != nil {
			return nil, toBifrostError(fmt.Errorf("failed to download generated image: %w", dlErr), schemas.ImageGenerationRequest, request.Model)
		}
		if idx == 0 {
			if cfg, fmtName, decErr := image.DecodeConfig(bytes.NewReader(imgBytes)); decErr == nil && cfg.Width > 0 && cfg.Height > 0 {
				firstSize = fmt.Sprintf("%dx%d", cfg.Width, cfg.Height)
				firstFormat = fmtName
			} else if strings.Contains(ct, "png") {
				firstFormat = "png"
			} else {
				firstFormat = "jpeg"
			}
		}
		revPrompt := img.RevisedPrompt
		if revPrompt == "" {
			revPrompt = request.Input.Prompt
		}
		dataList = append(dataList, schemas.ImageData{
			B64JSON:       base64.StdEncoding.EncodeToString(imgBytes),
			RevisedPrompt: revPrompt,
			Index:         idx,
		})
	}

	resp := &schemas.BifrostImageGenerationResponse{
		ID:      "img-" + uuid.New().String(),
		Created: time.Now().Unix(),
		Model:   modelInfo.ModelName,
		Data:    dataList,
		ImageGenerationResponseParameters: &schemas.ImageGenerationResponseParameters{
			Size:         firstSize,
			OutputFormat: firstFormat,
		},
		ExtraFields: schemas.BifrostResponseExtraFields{
			RequestType:             schemas.ImageGenerationRequest,
			Provider:                schemas.GeminiWeb,
			OriginalModelRequested:  request.Model,
			ResolvedModelUsed:       modelInfo.ModelName,
			Latency:                 time.Since(startTime).Milliseconds(),
			ProviderResponseHeaders: map[string]string{},
		},
	}
	return resp, nil
}

func buildImagePrompt(prompt string, params *schemas.ImageGenerationParameters) string {
	clean := strings.TrimSpace(prompt)
	var qualifiers []string
	if params != nil {
		if params.AspectRatio != nil && strings.TrimSpace(*params.AspectRatio) != "" {
			qualifiers = append(qualifiers, "aspect ratio "+strings.TrimSpace(*params.AspectRatio))
		} else if params.Size != nil && strings.TrimSpace(*params.Size) != "" {
			qualifiers = append(qualifiers, "size "+strings.TrimSpace(*params.Size))
		}
		if params.OutputFormat != nil && strings.EqualFold(strings.TrimSpace(*params.OutputFormat), "gif") {
			qualifiers = append(qualifiers, "animated GIF")
		}
	}
	if len(qualifiers) > 0 {
		return "Generate an image (" + strings.Join(qualifiers, ", ") + "): " + clean
	}
	return "Generate an image: " + clean
}

// VideoGeneration generates Veo MP4 videos via Gemini Web using Temporary chat mode.
func (provider *GeminiWebProvider) VideoGeneration(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoGenerationRequest,
) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.GeminiWeb, provider.customProviderConfig, schemas.VideoGenerationRequest); err != nil {
		return nil, err
	}
	if request == nil || request.Input == nil || strings.TrimSpace(request.Input.Prompt) == "" {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     schemas.Ptr(http.StatusBadRequest),
			Error:          &schemas.ErrorField{Message: "prompt is required for video generation"},
		}
	}

	startTime := time.Now()
	client, err := provider.manager.getClient(key)
	if err != nil {
		return nil, toBifrostError(err, schemas.VideoGenerationRequest, request.Model)
	}
	modelInfo, err := provider.manager.resolveModel(ctx, client, request.Model)
	if err != nil {
		return nil, toBifrostError(err, schemas.VideoGenerationRequest, request.Model)
	}

	promptText := buildVideoPrompt(request.Input.Prompt, request.Params)
	opts := gemini.StreamOptions{
		Model:           modelInfo,
		ThinkingLevel:   1,
		Temporary:       true,
		Language:        "en",
		ProtocolMode:    "web",
		PersonalContext: "off",
		NoFrameTimeout:  defaultNoFrameTimeout,
	}

	var lastFrame gemini.Frame
	upstream, err := client.StreamGenerateLive(ctx, promptText, opts, func(update *gemini.LineParseResult) error {
		for _, f := range update.Frames {
			lastFrame = f
		}
		return nil
	})
	if err != nil {
		return nil, toBifrostError(err, schemas.VideoGenerationRequest, request.Model)
	}
	if upstream != nil && upstream.Status != http.StatusOK {
		return nil, toBifrostError(fmt.Errorf("upstream HTTP %d during video generation", upstream.Status), schemas.VideoGenerationRequest, request.Model)
	}
	if len(lastFrame.GeneratedVideos) == 0 {
		msg := strings.TrimSpace(lastFrame.Text)
		if msg == "" {
			msg = "gemini-web did not return any generated video (account may not have Veo video generation enabled)"
		}
		return nil, toBifrostError(fmt.Errorf("%s", msg), schemas.VideoGenerationRequest, request.Model)
	}

	videoID := "vid-" + uuid.New().String()
	outputs := make([]schemas.VideoOutput, 0, len(lastFrame.GeneratedVideos))
	for i, vid := range lastFrame.GeneratedVideos {
		vidBytes, ct, dlErr := client.DownloadMedia(ctx, vid.URL, vid.StreamURL)
		if dlErr != nil {
			return nil, toBifrostError(fmt.Errorf("failed to download generated video: %w", dlErr), schemas.VideoGenerationRequest, request.Model)
		}
		if ct == "" || ct == "application/octet-stream" {
			ct = "video/mp4"
		}
		if i == 0 {
			provider.manager.putVideo(&cachedVideo{
				id:          videoID,
				model:       modelInfo.ModelName,
				prompt:      request.Input.Prompt,
				contentType: ct,
				data:        vidBytes,
				createdAt:   time.Now(),
			})
		}
		b64 := base64.StdEncoding.EncodeToString(vidBytes)
		outputs = append(outputs, schemas.VideoOutput{
			ID:          videoID,
			Type:        schemas.VideoOutputTypeBase64,
			Base64Data:  &b64,
			ContentType: ct,
		})
	}

	nowUnix := time.Now().Unix()
	progress := 100.0
	resp := &schemas.BifrostVideoGenerationResponse{
		ID:          videoID,
		Object:      "video",
		CreatedAt:   startTime.Unix(),
		CompletedAt: &nowUnix,
		Model:       modelInfo.ModelName,
		Prompt:      request.Input.Prompt,
		Progress:    &progress,
		Status:      schemas.VideoStatusCompleted,
		Videos:      outputs,
		ExtraFields: schemas.BifrostResponseExtraFields{
			RequestType:            schemas.VideoGenerationRequest,
			Provider:               schemas.GeminiWeb,
			OriginalModelRequested: request.Model,
			ResolvedModelUsed:      modelInfo.ModelName,
			Latency:                time.Since(startTime).Milliseconds(),
		},
	}
	return resp, nil
}

func buildVideoPrompt(prompt string, params *schemas.VideoGenerationParameters) string {
	clean := strings.TrimSpace(prompt)
	var qualifiers []string
	if params != nil {
		if params.Seconds != nil && strings.TrimSpace(*params.Seconds) != "" {
			qualifiers = append(qualifiers, strings.TrimSpace(*params.Seconds)+" seconds")
		}
		if strings.TrimSpace(params.Size) != "" {
			qualifiers = append(qualifiers, "size "+strings.TrimSpace(params.Size))
		}
	}
	if len(qualifiers) > 0 {
		return "Generate a video (" + strings.Join(qualifiers, ", ") + "): " + clean
	}
	return "Generate a video: " + clean
}

// VideoRetrieve retrieves metadata for a recently generated Gemini Web video from the bounded cache.
func (provider *GeminiWebProvider) VideoRetrieve(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoRetrieveRequest,
) (*schemas.BifrostVideoGenerationResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.GeminiWeb, provider.customProviderConfig, schemas.VideoRetrieveRequest); err != nil {
		return nil, err
	}
	if request == nil || strings.TrimSpace(request.ID) == "" {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     schemas.Ptr(http.StatusBadRequest),
			Error:          &schemas.ErrorField{Message: "video id is required"},
		}
	}
	v, ok := provider.manager.getVideo(strings.TrimSpace(request.ID))
	if !ok {
		return nil, &schemas.BifrostError{
			IsBifrostError: false,
			StatusCode:     schemas.Ptr(http.StatusNotFound),
			Error:          &schemas.ErrorField{Message: "video not found or expired: " + request.ID},
		}
	}
	ts := v.createdAt.Unix()
	progress := 100.0
	b64 := base64.StdEncoding.EncodeToString(v.data)
	return &schemas.BifrostVideoGenerationResponse{
		ID:          v.id,
		Object:      "video",
		CreatedAt:   ts,
		CompletedAt: &ts,
		Model:       v.model,
		Prompt:      v.prompt,
		Progress:    &progress,
		Status:      schemas.VideoStatusCompleted,
		Videos: []schemas.VideoOutput{
			{
				ID:          v.id,
				Type:        schemas.VideoOutputTypeBase64,
				Base64Data:  &b64,
				ContentType: v.contentType,
			},
		},
		ExtraFields: schemas.BifrostResponseExtraFields{
			RequestType: schemas.VideoRetrieveRequest,
			Provider:    schemas.GeminiWeb,
		},
	}, nil
}

// VideoDownload serves raw MP4 bytes for a recently generated Gemini Web video from the bounded cache.
func (provider *GeminiWebProvider) VideoDownload(
	ctx *schemas.BifrostContext,
	key schemas.Key,
	request *schemas.BifrostVideoDownloadRequest,
) (*schemas.BifrostVideoDownloadResponse, *schemas.BifrostError) {
	if err := providerUtils.CheckOperationAllowed(schemas.GeminiWeb, provider.customProviderConfig, schemas.VideoDownloadRequest); err != nil {
		return nil, err
	}
	if request == nil || strings.TrimSpace(request.ID) == "" {
		return nil, &schemas.BifrostError{
			IsBifrostError: true,
			StatusCode:     schemas.Ptr(http.StatusBadRequest),
			Error:          &schemas.ErrorField{Message: "video id is required"},
		}
	}
	v, ok := provider.manager.getVideo(strings.TrimSpace(request.ID))
	if !ok {
		return nil, &schemas.BifrostError{
			IsBifrostError: false,
			StatusCode:     schemas.Ptr(http.StatusNotFound),
			Error:          &schemas.ErrorField{Message: "video not found or expired: " + request.ID},
		}
	}
	return &schemas.BifrostVideoDownloadResponse{
		VideoID:     v.id,
		Content:     v.data,
		ContentType: v.contentType,
		ExtraFields: schemas.BifrostResponseExtraFields{
			RequestType: schemas.VideoDownloadRequest,
			Provider:    schemas.GeminiWeb,
		},
	}, nil
}
