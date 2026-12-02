package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/egress"
)

// DefaultOpenAIBaseURL is OpenRouter, the install's model when it names
// no other OpenAI-compatible server (#2109).
const DefaultOpenAIBaseURL = "https://openrouter.ai/api/v1"

// DefaultSystemPrompt frames every live turn: who omnibot is and how it
// reaches the fleet.
const DefaultSystemPrompt = "You are omnibot, the assistant inside Omniglass, an observability and control plane for AV and IT fleets. " +
	"You act for the person you talk to, with their permissions, only through the tools offered. " +
	"Read before you change, address things by name, and say plainly what you did and what you found. " +
	"A credential is never yours to see: a tool tells you only whether one is present."

// OpenAI is a live model behind any OpenAI-compatible chat completions
// server: OpenRouter by default, or OpenAI, Ollama, vLLM and LM Studio by
// base URL. Key is the bearer the server is called with; it is never part of
// an error.
type OpenAI struct {
	BaseURL string
	Model   string
	Key     string
	System  string
	// Client sends the request; the server passes its egress client, so the
	// call is judged by the install's egress contract. Nil is a plain client.
	Client Doer
	// Sleep waits between attempts; nil waits on a timer. A test seam.
	Sleep func(context.Context, time.Duration) error
}

// Doer sends one HTTP request: an *http.Client or an *egress.Client.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

type chatMessage struct {
	Role       string     `json:"role"`
	Content    *string    `json:"content"`
	ToolCalls  []chatCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Reasoning is read only: the servers that send a chain of thought in a
	// field of its own name it one of these. It is never written back.
	ReasoningContent string `json:"reasoning_content,omitempty"`
	Reasoning        string `json:"reasoning,omitempty"`
}

type chatCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string `json:"name"`
		Description string `json:"description,omitempty"`
		Parameters  any    `json:"parameters,omitempty"`
	} `json:"function"`
}

type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Tools    []chatTool    `json:"tools,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
}

// retryAttempts bounds the calls one turn makes to a server that keeps
// failing; retryBase is the first wait, doubled after each failure.
const (
	retryAttempts = 4
	retryBase     = 500 * time.Millisecond
	maxRetryWait  = 30 * time.Second
)

// Next asks the server for the next turn. A transient failure (a 429, a 500,
// 502, 503 or 504, a dropped connection) is retried a bounded number of times
// with a jittered, growing wait, so one blip does not end a long run; a refusal
// retrying cannot change (400, 401, 403) is returned at once.
func (p *OpenAI) Next(ctx context.Context, messages []Message, tools []Tool) (Turn, error) {
	body, err := json.Marshal(p.request(messages, tools))
	if err != nil {
		return Turn{}, fmt.Errorf("the model request: %w", err)
	}
	for attempt := 1; ; attempt++ {
		turn, retry, wait, err := p.once(ctx, body)
		if err == nil || !retry || ctx.Err() != nil {
			return turn, err
		}
		if attempt >= retryAttempts {
			return Turn{}, fmt.Errorf("%w (gave up after %d attempts)", err, attempt)
		}
		if wait <= 0 {
			wait = backoff(attempt)
		}
		if err := p.sleep(ctx, min(wait, maxRetryWait)); err != nil {
			return Turn{}, err
		}
	}
}

func (p *OpenAI) sleep(ctx context.Context, d time.Duration) error {
	if p.Sleep != nil {
		return p.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// backoff is the wait after the nth failed attempt: retryBase doubled each
// time, then cut to between half and all of itself so runs do not retry in step.
func backoff(attempt int) time.Duration {
	d := retryBase << (attempt - 1)
	return d/2 + time.Duration(rand.Int64N(int64(d/2)+1))
}

// retryableStatus reports whether a server's refusal may pass on its own.
func retryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// retryAfter reads a Retry-After header, in seconds or as a date; zero when
// absent or unreadable.
func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

// once makes one call. retry says whether a failure is worth another, and
// wait is the server's own Retry-After when it sent one.
func (p *OpenAI) once(ctx context.Context, body []byte) (turn Turn, retry bool, wait time.Duration, err error) {
	endpoint := strings.TrimRight(p.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return Turn{}, false, 0, fmt.Errorf("the model's base URL: %w", p.scrub(err))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.Key)
	var client Doer = &http.Client{Timeout: 2 * time.Minute}
	if p.Client != nil {
		client = p.Client
	}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		// A destination the egress contract refuses is the same on every try.
		return Turn{}, !errors.Is(err, egress.ErrRefused), 0, fmt.Errorf("could not reach the model at %s: %w", req.URL.Host, p.scrub(err))
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return Turn{}, true, 0, fmt.Errorf("read the model's answer: %w", p.scrub(err))
	}
	if resp.StatusCode != http.StatusOK {
		return Turn{}, retryableStatus(resp.StatusCode), retryAfter(resp.Header), p.statusErr(resp.StatusCode, raw)
	}
	var out chatResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return Turn{}, false, 0, errors.New("the model's answer could not be read")
	}
	if len(out.Choices) == 0 {
		return Turn{}, false, 0, errors.New("the model gave no answer")
	}
	turn, err = turnFrom(out.Choices[0].Message)
	return turn, false, 0, err
}

func (p *OpenAI) request(messages []Message, tools []Tool) chatRequest {
	r := chatRequest{Model: p.Model}
	if p.System != "" {
		r.Messages = append(r.Messages, chatMessage{Role: "system", Content: text(p.System)})
	}
	for _, m := range messages {
		cm := chatMessage{Role: string(m.Role), ToolCallID: m.ToolCallID}
		if m.Text != "" || m.Role != RoleAssistant {
			cm.Content = text(m.Text)
		}
		for _, c := range m.ToolCalls {
			var wc chatCall
			wc.ID, wc.Type = c.ID, "function"
			wc.Function.Name = c.Name
			wc.Function.Arguments = "{}"
			if len(c.Arguments) > 0 {
				if b, err := json.Marshal(c.Arguments); err == nil {
					wc.Function.Arguments = string(b)
				}
			}
			cm.ToolCalls = append(cm.ToolCalls, wc)
		}
		r.Messages = append(r.Messages, cm)
	}
	for _, t := range tools {
		var ct chatTool
		ct.Type = "function"
		ct.Function.Name, ct.Function.Description, ct.Function.Parameters = t.Name, t.Description, t.InputSchema
		r.Tools = append(r.Tools, ct)
	}
	return r
}

func turnFrom(m chatMessage) (Turn, error) {
	var t Turn
	if m.Content != nil {
		t.Reasoning, t.Text = splitReasoning(*m.Content)
	}
	field := strings.TrimSpace(m.ReasoningContent)
	if field == "" {
		field = strings.TrimSpace(m.Reasoning)
	}
	if field != "" {
		if t.Reasoning != "" {
			field += "\n\n" + t.Reasoning
		}
		t.Reasoning = field
	}
	for _, c := range m.ToolCalls {
		call := ToolCall{ID: c.ID, Name: c.Function.Name}
		if a := strings.TrimSpace(c.Function.Arguments); a != "" && a != "{}" {
			if err := json.Unmarshal([]byte(a), &call.Arguments); err != nil {
				return Turn{}, fmt.Errorf("the model called %s with arguments that are not a JSON object", c.Function.Name)
			}
		}
		t.ToolCalls = append(t.ToolCalls, call)
	}
	if t.Text == "" && len(t.ToolCalls) == 0 {
		return Turn{}, errors.New("the model gave no answer")
	}
	return t, nil
}

const (
	reasoningOpen  = "<reasoning>"
	reasoningClose = "</reasoning>"
)

// splitReasoning pulls every <reasoning> block (Bedrock's gpt-oss inlines its
// chain of thought so, and after a tool call it may follow some text rather
// than lead) off a message's content: the blocks joined, and the rest as the
// answer. An unclosed block is reasoning to the end only where the reply leads
// with it; after answer text it is a literal mention and stays in the answer.
func splitReasoning(content string) (reasoning, answer string) {
	rest := content
	var blocks, answers []string
	for {
		start := strings.Index(rest, reasoningOpen)
		if start < 0 {
			answers = append(answers, rest)
			break
		}
		answers = append(answers, rest[:start])
		body := rest[start+len(reasoningOpen):]
		end := strings.Index(body, reasoningClose)
		if end < 0 {
			if strings.TrimSpace(strings.Join(answers, "")) == "" {
				blocks = append(blocks, strings.TrimSpace(body))
			} else {
				// Mid-answer with no close: a literal mention, kept with all after it.
				answers[len(answers)-1] += rest[start:]
			}
			break
		}
		blocks = append(blocks, strings.TrimSpace(body[:end]))
		rest = body[end+len(reasoningClose):]
	}
	var kept []string
	for _, a := range answers {
		if a = strings.TrimSpace(a); a != "" {
			kept = append(kept, a)
		}
	}
	var think []string
	for _, b := range blocks {
		if b != "" {
			think = append(think, b)
		}
	}
	return strings.Join(think, "\n\n"), strings.Join(kept, "\n\n")
}

// statusErr names a refused request by its cause, with the server's own
// message when it gives one, the key cut out of it.
func (p *OpenAI) statusErr(status int, raw []byte) error {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	detail := ""
	if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
		// Scrub before cutting: a cut through an echoed key would leave its
		// head where ReplaceAll can no longer see it.
		detail = p.scrubText(e.Error.Message)
		if len(detail) > 200 {
			detail = strings.ToValidUTF8(detail[:200], "")
		}
		detail = ": " + detail
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fmt.Errorf("the model server refused the key (%d)%s", status, detail)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("the model server's rate limit was reached (429)%s", detail)
	default:
		return fmt.Errorf("the model server answered %d%s", status, detail)
	}
}

func (p *OpenAI) scrub(err error) error { return errors.New(p.scrubText(err.Error())) }

func (p *OpenAI) scrubText(s string) string {
	if p.Key == "" {
		return s
	}
	return strings.ReplaceAll(s, p.Key, "[key]")
}

func text(s string) *string { return &s }
