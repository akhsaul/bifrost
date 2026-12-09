package search

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/maximhq/bifrost/core/schemas"
)

// FormatSearchAnswerText formats a BifrostSearchResponse into a clean assistant message text
// containing the synthesized answer (if present) and numbered web sources.
func FormatSearchAnswerText(resp *schemas.BifrostSearchResponse) string {
	if resp == nil {
		return "No search results found."
	}
	var sb strings.Builder
	if strings.TrimSpace(resp.Answer) != "" {
		sb.WriteString(strings.TrimSpace(resp.Answer))
	}
	if len(resp.Results) > 0 {
		if sb.Len() > 0 {
			sb.WriteString("\n\nSources:\n")
		} else {
			sb.WriteString("Search Results:\n")
		}
		for i, item := range resp.Results {
			title := strings.TrimSpace(item.Title)
			if title == "" {
				title = item.URL
			}
			fmt.Fprintf(&sb, "[%d] [%s](%s)", i+1, title, item.URL)
			if strings.TrimSpace(item.Content) != "" && strings.TrimSpace(resp.Answer) == "" {
				fmt.Fprintf(&sb, "\n%s", strings.TrimSpace(item.Content))
			}
			sb.WriteString("\n")
		}
	}
	if sb.Len() == 0 {
		return "No search results found."
	}
	return strings.TrimRight(sb.String(), "\n")
}

func buildChatAnnotations(resp *schemas.BifrostSearchResponse) ([]schemas.ChatAssistantMessageAnnotation, []schemas.SearchResult, []string) {
	if resp == nil || len(resp.Results) == 0 {
		return nil, nil, nil
	}
	annotations := make([]schemas.ChatAssistantMessageAnnotation, 0, len(resp.Results))
	searchResults := make([]schemas.SearchResult, 0, len(resp.Results))
	citations := make([]string, 0, len(resp.Results))
	for _, r := range resp.Results {
		urlStr := strings.TrimSpace(r.URL)
		if urlStr == "" {
			continue
		}
		title := strings.TrimSpace(r.Title)
		if title == "" {
			title = urlStr
		}
		var snippetPtr *string
		if s := strings.TrimSpace(r.Content); s != "" {
			snippetPtr = &s
		}
		var datePtr *string
		if d := strings.TrimSpace(r.PublishedDate); d != "" {
			datePtr = &d
		}
		annotations = append(annotations, schemas.ChatAssistantMessageAnnotation{
			Type: "url_citation",
			URLCitation: schemas.ChatAssistantMessageAnnotationCitation{
				Title: title,
				URL:   &urlStr,
				Text:  snippetPtr,
			},
		})
		searchResults = append(searchResults, schemas.SearchResult{
			Title:   title,
			URL:     urlStr,
			Snippet: snippetPtr,
			Date:    datePtr,
		})
		citations = append(citations, urlStr)
	}
	return annotations, searchResults, citations
}

func searchUsageToLLMUsage(u schemas.SearchUsage) *schemas.BifrostLLMUsage {
	out := &schemas.BifrostLLMUsage{
		PromptTokens:     u.InputTokens,
		CompletionTokens: u.OutputTokens,
		TotalTokens:      u.TotalTokens,
	}
	if u.Cost > 0 {
		out.Cost = &schemas.BifrostCost{
			TotalCost: u.Cost,
		}
	}
	return out
}

// FormatSearchAsChatResponse converts a BifrostSearchResponse into a BifrostChatResponse.
func FormatSearchAsChatResponse(resp *schemas.BifrostSearchResponse, req *schemas.BifrostChatRequest) *schemas.BifrostChatResponse {
	text := FormatSearchAnswerText(resp)
	annotations, searchResults, citations := buildChatAnnotations(resp)
	model := ""
	var reqProvider schemas.ModelProvider
	if req != nil {
		model = req.Model
		reqProvider = req.Provider
	}
	if resp != nil && resp.Model != "" {
		model = resp.Model
	}
	if model == "" && resp != nil {
		model = resp.Provider
	}

	stop := string(schemas.BifrostFinishReasonStop)
	msg := &schemas.ChatMessage{
		Role:    schemas.ChatMessageRoleAssistant,
		Content: &schemas.ChatMessageContent{ContentStr: &text},
	}
	if len(annotations) > 0 {
		msg.ChatAssistantMessage = &schemas.ChatAssistantMessage{
			Annotations: annotations,
		}
	}

	var usage *schemas.BifrostLLMUsage
	if resp != nil {
		usage = searchUsageToLLMUsage(resp.Usage)
	}

	out := &schemas.BifrostChatResponse{
		ID:            "chatcmpl-search-" + uuid.New().String(),
		Object:        "chat.completion",
		Created:       int(time.Now().Unix()),
		Model:         model,
		Usage:         usage,
		SearchResults: searchResults,
		Citations:     citations,
		Choices: []schemas.BifrostResponseChoice{
			{
				Index:        0,
				FinishReason: &stop,
				ChatNonStreamResponseChoice: &schemas.ChatNonStreamResponseChoice{
					Message: msg,
				},
			},
		},
	}
	out.ExtraFields.RequestType = schemas.ChatCompletionRequest
	out.ExtraFields.Provider = reqProvider
	if resp != nil && resp.Provider != "" {
		out.ExtraFields.Provider = schemas.ModelProvider(resp.Provider)
	}
	out.ExtraFields.OriginalModelRequested = model
	out.ExtraFields.ResolvedModelUsed = model
	if resp != nil {
		out.ExtraFields.Latency = resp.LatencyMs
	}
	return out
}

// FormatSearchAsResponsesResponse converts a BifrostSearchResponse into a BifrostResponsesResponse.
func FormatSearchAsResponsesResponse(resp *schemas.BifrostSearchResponse, req *schemas.BifrostResponsesRequest) *schemas.BifrostResponsesResponse {
	text := FormatSearchAnswerText(resp)
	model := ""
	var reqProvider schemas.ModelProvider
	if req != nil {
		model = req.Model
		reqProvider = req.Provider
	}
	if resp != nil && resp.Model != "" {
		model = resp.Model
	}
	if model == "" && resp != nil {
		model = resp.Provider
	}

	var sources []schemas.ResponsesWebSearchToolCallActionSearchSource
	var annotations []schemas.ResponsesOutputMessageContentTextAnnotation
	if resp != nil {
		for _, r := range resp.Results {
			u := strings.TrimSpace(r.URL)
			if u == "" {
				continue
			}
			title := strings.TrimSpace(r.Title)
			if title == "" {
				title = u
			}
			sources = append(sources, schemas.ResponsesWebSearchToolCallActionSearchSource{
				Type:  "url",
				Name:  title,
				Title: &title,
				URL:   u,
			})
			annotations = append(annotations, schemas.ResponsesOutputMessageContentTextAnnotation{
				Type:  "url_citation",
				Title: &title,
				URL:   &u,
			})
		}
	}

	respID := "resp-search-" + uuid.New().String()
	wsID := "ws-" + uuid.New().String()
	msgID := "msg-" + uuid.New().String()
	nowUnix := int(time.Now().Unix())
	statusCompleted := "completed"
	wsType := schemas.ResponsesMessageTypeWebSearchCall
	msgType := schemas.ResponsesMessageTypeMessage
	roleAssistant := schemas.ResponsesInputMessageRoleAssistant
	blockType := schemas.ResponsesOutputMessageContentTypeText

	var wsAction *schemas.ResponsesWebSearchToolCallAction
	if resp != nil {
		q := resp.Query
		wsAction = &schemas.ResponsesWebSearchToolCallAction{
			Type:    "search",
			Query:   &q,
			Queries: []string{q},
			Sources: sources,
		}
	}

	output := []schemas.ResponsesMessage{
		{
			ID:     &wsID,
			Type:   &wsType,
			Status: &statusCompleted,
			ResponsesToolMessage: &schemas.ResponsesToolMessage{
				Action: &schemas.ResponsesToolMessageActionStruct{
					ResponsesWebSearchToolCallAction: wsAction,
				},
			},
		},
		{
			ID:     &msgID,
			Type:   &msgType,
			Role:   &roleAssistant,
			Status: &statusCompleted,
			Content: &schemas.ResponsesMessageContent{
				ContentBlocks: []schemas.ResponsesMessageContentBlock{
					{
						Type: blockType,
						Text: &text,
						ResponsesOutputMessageContentText: &schemas.ResponsesOutputMessageContentText{
							Annotations: annotations,
						},
					},
				},
			},
		},
	}

	var usage *schemas.ResponsesResponseUsage
	if resp != nil {
		usage = searchUsageToLLMUsage(resp.Usage).ToResponsesResponseUsage()
	}

	out := &schemas.BifrostResponsesResponse{
		ID:          &respID,
		Object:      "response",
		CreatedAt:   nowUnix,
		CompletedAt: &nowUnix,
		Status:      &statusCompleted,
		Model:       model,
		Output:      output,
		Usage:       usage,
	}
	out.ExtraFields.RequestType = schemas.ResponsesRequest
	out.ExtraFields.Provider = reqProvider
	if resp != nil && resp.Provider != "" {
		out.ExtraFields.Provider = schemas.ModelProvider(resp.Provider)
	}
	out.ExtraFields.OriginalModelRequested = model
	out.ExtraFields.ResolvedModelUsed = model
	if resp != nil {
		out.ExtraFields.Latency = resp.LatencyMs
	}
	return out
}

// FormatSearchAsChatStreamChunks builds a valid Chat Completions SSE chunk sequence from resp.
func FormatSearchAsChatStreamChunks(resp *schemas.BifrostSearchResponse, req *schemas.BifrostChatRequest) []*schemas.BifrostStreamChunk {
	full := FormatSearchAsChatResponse(resp, req)
	text := ""
	var annotations []schemas.ChatAssistantMessageAnnotation
	if len(full.Choices) > 0 && full.Choices[0].ChatNonStreamResponseChoice != nil && full.Choices[0].Message != nil {
		if full.Choices[0].Message.Content != nil && full.Choices[0].Message.Content.ContentStr != nil {
			text = *full.Choices[0].Message.Content.ContentStr
		}
		if full.Choices[0].Message.ChatAssistantMessage != nil {
			annotations = full.Choices[0].Message.ChatAssistantMessage.Annotations
		}
	}

	role := string(schemas.ChatMessageRoleAssistant)
	stop := string(schemas.BifrostFinishReasonStop)

	deltaChunk := &schemas.BifrostChatResponse{
		ID:      full.ID,
		Object:  "chat.completion.chunk",
		Created: full.Created,
		Model:   full.Model,
		Choices: []schemas.BifrostResponseChoice{
			{
				Index: 0,
				ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{
					Delta: &schemas.ChatStreamResponseChoiceDelta{
						Role:        &role,
						Content:     &text,
						Annotations: annotations,
					},
				},
			},
		},
		ExtraFields: full.ExtraFields,
	}
	deltaChunk.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest

	finalChunk := &schemas.BifrostChatResponse{
		ID:            full.ID,
		Object:        "chat.completion.chunk",
		Created:       full.Created,
		Model:         full.Model,
		Usage:         full.Usage,
		SearchResults: full.SearchResults,
		Citations:     full.Citations,
		Choices: []schemas.BifrostResponseChoice{
			{
				Index:                    0,
				FinishReason:             &stop,
				ChatStreamResponseChoice: &schemas.ChatStreamResponseChoice{Delta: &schemas.ChatStreamResponseChoiceDelta{}},
			},
		},
		ExtraFields: full.ExtraFields,
	}
	finalChunk.ExtraFields.RequestType = schemas.ChatCompletionStreamRequest

	return []*schemas.BifrostStreamChunk{
		{BifrostChatResponse: deltaChunk},
		{BifrostChatResponse: finalChunk},
	}
}

// FormatSearchAsResponsesStreamChunks builds a valid Responses API SSE event sequence from resp.
func FormatSearchAsResponsesStreamChunks(resp *schemas.BifrostSearchResponse, req *schemas.BifrostResponsesRequest) []*schemas.BifrostStreamChunk {
	full := FormatSearchAsResponsesResponse(resp, req)
	text := FormatSearchAnswerText(resp)
	msgIdx := 1
	contentIdx := 0
	var msgItem *schemas.ResponsesMessage
	if len(full.Output) > 1 {
		msgItem = &full.Output[1]
	} else if len(full.Output) == 1 {
		msgIdx = 0
		msgItem = &full.Output[0]
	}
	var itemID *string
	var part *schemas.ResponsesMessageContentBlock
	if msgItem != nil {
		itemID = msgItem.ID
		if msgItem.Content != nil && len(msgItem.Content.ContentBlocks) > 0 {
			part = &msgItem.Content.ContentBlocks[0]
		}
	}

	inProgress := "in_progress"
	createdResp := *full
	createdResp.Status = &inProgress
	createdResp.CompletedAt = nil
	createdResp.Output = nil
	createdResp.Usage = nil

	extra := full.ExtraFields
	extra.RequestType = schemas.ResponsesStreamRequest

	seq := 0
	next := func(r *schemas.BifrostResponsesStreamResponse) *schemas.BifrostStreamChunk {
		r.SequenceNumber = seq
		r.ExtraFields = extra
		seq++
		return &schemas.BifrostStreamChunk{BifrostResponsesStreamResponse: r}
	}

	chunks := []*schemas.BifrostStreamChunk{
		next(&schemas.BifrostResponsesStreamResponse{
			Type:     schemas.ResponsesStreamResponseTypeCreated,
			Response: &createdResp,
		}),
	}
	if len(full.Output) > 1 {
		wsIdx := 0
		wsItem := full.Output[0]
		chunks = append(chunks,
			next(&schemas.BifrostResponsesStreamResponse{
				Type:        schemas.ResponsesStreamResponseTypeOutputItemAdded,
				OutputIndex: &wsIdx,
				Item:        &wsItem,
			}),
			next(&schemas.BifrostResponsesStreamResponse{
				Type:        schemas.ResponsesStreamResponseTypeWebSearchCallCompleted,
				OutputIndex: &wsIdx,
				ItemID:      wsItem.ID,
			}),
			next(&schemas.BifrostResponsesStreamResponse{
				Type:        schemas.ResponsesStreamResponseTypeOutputItemDone,
				OutputIndex: &wsIdx,
				Item:        &wsItem,
			}),
		)
	}
	if msgItem != nil {
		chunks = append(chunks,
			next(&schemas.BifrostResponsesStreamResponse{
				Type:        schemas.ResponsesStreamResponseTypeOutputItemAdded,
				OutputIndex: &msgIdx,
				Item:        msgItem,
			}),
			next(&schemas.BifrostResponsesStreamResponse{
				Type:         schemas.ResponsesStreamResponseTypeContentPartAdded,
				OutputIndex:  &msgIdx,
				ContentIndex: &contentIdx,
				ItemID:       itemID,
				Part:         part,
			}),
			next(&schemas.BifrostResponsesStreamResponse{
				Type:         schemas.ResponsesStreamResponseTypeOutputTextDelta,
				OutputIndex:  &msgIdx,
				ContentIndex: &contentIdx,
				ItemID:       itemID,
				Delta:        &text,
			}),
			next(&schemas.BifrostResponsesStreamResponse{
				Type:         schemas.ResponsesStreamResponseTypeOutputTextDone,
				OutputIndex:  &msgIdx,
				ContentIndex: &contentIdx,
				ItemID:       itemID,
				Text:         &text,
			}),
			next(&schemas.BifrostResponsesStreamResponse{
				Type:         schemas.ResponsesStreamResponseTypeContentPartDone,
				OutputIndex:  &msgIdx,
				ContentIndex: &contentIdx,
				ItemID:       itemID,
				Part:         part,
			}),
			next(&schemas.BifrostResponsesStreamResponse{
				Type:        schemas.ResponsesStreamResponseTypeOutputItemDone,
				OutputIndex: &msgIdx,
				Item:        msgItem,
			}),
		)
	}
	chunks = append(chunks,
		next(&schemas.BifrostResponsesStreamResponse{
			Type:     schemas.ResponsesStreamResponseTypeCompleted,
			Response: full,
		}),
	)
	return chunks
}

// StreamChunksToChannel delivers formatted stream chunks into a buffered channel and closes it.
func StreamChunksToChannel(ctx *schemas.BifrostContext, chunks []*schemas.BifrostStreamChunk) chan *schemas.BifrostStreamChunk {
	if ctx != nil {
		ctx.SetValue(schemas.BifrostContextKeyStreamEndIndicator, true)
	}
	ch := make(chan *schemas.BifrostStreamChunk, len(chunks))
	for _, c := range chunks {
		ch <- c
	}
	close(ch)
	return ch
}
