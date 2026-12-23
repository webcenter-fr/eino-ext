package copilot

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"

	"emperror.dev/errors"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/sirupsen/logrus"
)

// Stream sends chat completion messages and returns a stream of responses.
func (m *CopilotModel) Stream(ctx context.Context, in []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	resolvedModel := m.resolveModel(opts...)

	switch {
	case IsFusionModel(resolvedModel):
		selected, err := m.resolveFusion(ctx, in)
		if err != nil {
			return nil, err
		}
		// Inject the resolved model so buildChatRequest/buildResponsesRequest
		// and useResponsesAPI see the concrete ID, not the Fusion sentinel.
		// applyAutoSession already propagated the session token.
		opts = append([]model.Option{model.WithModel(selected)}, opts...)
		resolvedModel = selected
	case IsAutoModel(resolvedModel):
		selected, err := m.ensureAutoModel(ctx)
		if err != nil {
			return nil, err
		}
		// Inject the resolved model so buildChatRequest/buildResponsesRequest
		// and useResponsesAPI see the concrete ID, not "auto".
		opts = append([]model.Option{model.WithModel(selected)}, opts...)
		resolvedModel = selected
		// Session token was acquired by ensureAutoModel; skip ensureSessionToken.
	default:
		if err := m.ensureSessionToken(ctx, resolvedModel); err != nil {
			return nil, err
		}
	}

	if m.useResponsesAPI(resolvedModel) {
		return m.streamResponses(ctx, in, opts...)
	}

	body, err := m.buildChatRequest(in, true, opts...)
	if err != nil {
		return nil, err
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return nil, errors.Wrap(err, "copilot: failed to marshal request")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return nil, errors.Wrap(err, "copilot: failed to create request")
	}
	req.Header.Set("Content-Type", "application/json")
	setAuthHeaders(req, m.lockedToken.get())
	setPerRequestHeaders(req, in)
	m.setCommonRequestHeaders(req)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, errors.Wrap(err, "copilot: request failed")
	}

	if resp.StatusCode != http.StatusOK {
		bodyBytes, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		bodyPreview := ""
		if readErr == nil {
			bodyPreview = redactErrorBody(bodyBytes, m.errorSecrets())
		}
		return nil, errors.Errorf("copilot: chat completions stream request for model %q returned status %d: %s", body.Model, resp.StatusCode, bodyPreview)
	}

	sr, sw := schema.Pipe[*schema.Message](1)

	go func() {
		//nolint:errcheck // goroutine close, error is irrelevant
		defer resp.Body.Close()
		defer sw.Close()

		if err := streamEvents(ctx, resp.Body, sw, m.logger); err != nil {
			sw.Send(nil, err)
		}
	}()

	return sr, nil
}

func streamEvents(ctx context.Context, body io.Reader, sw *schema.StreamWriter[*schema.Message], logger *logrus.Entry) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	var toolAccum map[int]*toolCallAccumState
	sawUsage := false

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}

		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}

		if strings.TrimSpace(data) == "[DONE]" {
			// Flush any remaining accumulated tool calls that were never
			// closed by a finish-reason chunk (defensive).
			if len(toolAccum) > 0 {
				msg := &schema.Message{
					Role:      schema.Assistant,
					ToolCalls: flushToolAccumToolCalls(toolAccum),
				}
				sw.Send(msg, nil)
			}
			if !sawUsage && logger != nil {
				logger.Debug("copilot: stream completed without a usage chunk — the gateway may not honor stream_options.include_usage; token/cost tracking will show 0 for this call")
			}
			return nil
		}

		var chunk copilotChatChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return errors.Wrap(err, "copilot: failed to parse stream chunk")
		}

		// Emit usage when the chunk carries it (stream_options.include_usage
		// usage-only final chunk typically has empty Choices).
		if chunk.Usage != nil {
			sawUsage = true
			if logger != nil {
				logger.Debugf("copilot: stream usage chunk received (prompt=%d completion=%d total=%d)", chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens, chunk.Usage.TotalTokens)
			}
			sw.Send(&schema.Message{
				Role: schema.Assistant,
				ResponseMeta: &schema.ResponseMeta{
					Usage: usageToTokenUsage(chunk.Usage),
				},
			}, nil)
		}

		for _, choice := range chunk.Choices {
			delta := choice.Delta

			msg := &schema.Message{Role: schema.Assistant}

			// Only emit human-readable reasoning_text to ReasoningContent.
			// reasoning_opaque is encrypted/binary content for cross-turn
			// round-trip only — it is NOT human-readable and must never be
			// used as the displayed reasoning text.
			if delta.ReasoningText != "" {
				reasoningMsg := &schema.Message{
					Role:             schema.Assistant,
					ReasoningContent: delta.ReasoningText,
				}
				// Persist opaque on the reasoning message itself so the
				// round-trip contract works even when reasoning and content
				// arrive in separate chunks (the common streaming case).
				if delta.ReasoningOpaque != "" {
					reasoningMsg.Extra = map[string]any{
						extraKeyReasoningOpaque: delta.ReasoningOpaque,
					}
				}
				sw.Send(reasoningMsg, nil)
			}

			// Process content delta.
			if delta.Content != "" {
				msg.Content = delta.Content
			}

			// Process tool call deltas.
			for _, tc := range delta.ToolCalls {
				if tc.Index == nil {
					continue
				}
				idx := *tc.Index
				if toolAccum == nil {
					toolAccum = make(map[int]*toolCallAccumState)
				}
				st, ok := toolAccum[idx]
				if !ok {
					st = &toolCallAccumState{}
					toolAccum[idx] = st
				}
				if tc.ID != "" {
					st.id = tc.ID
				}
				if tc.Function.Name != "" {
					st.name = tc.Function.Name
				}
				st.args += tc.Function.Arguments
			}

			// Set finish reason when present.
			if choice.FinishReason != nil {
				msg.ResponseMeta = &schema.ResponseMeta{
					FinishReason: mapFinishReason(*choice.FinishReason),
				}
			}

			// Emit accumulated tool calls on finish, sorted by index.
			if choice.FinishReason != nil && len(toolAccum) > 0 {
				msg.ToolCalls = append(msg.ToolCalls, flushToolAccumToolCalls(toolAccum)...)
				toolAccum = nil
			}

			// Send the message if it has content, tool calls, or a finish reason.
			if msg.Content != "" || len(msg.ToolCalls) > 0 || msg.ResponseMeta != nil {
				sw.Send(msg, nil)
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return errors.Wrap(err, "copilot: stream scanner error")
	}
	return nil
}

type toolCallAccumState struct {
	id, name, args string
}

// flushToolAccumToolCalls builds a sorted slice of ToolCalls from a tool-call
// accumulator map. The map keys are call indices; the result is sorted by
// ascending index.
func flushToolAccumToolCalls(acc map[int]*toolCallAccumState) []schema.ToolCall {
	indices := make([]int, 0, len(acc))
	for i := range acc {
		indices = append(indices, i)
	}
	sort.Ints(indices)
	out := make([]schema.ToolCall, 0, len(indices))
	for _, i := range indices {
		st := acc[i]
		idx := i
		out = append(out, schema.ToolCall{
			Index: &idx,
			ID:    st.id,
			Function: schema.FunctionCall{
				Name:      st.name,
				Arguments: st.args,
			},
		})
	}
	return out
}
