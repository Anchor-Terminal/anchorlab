// Package brain asks the model. The model runs on the lab box itself (llama.cpp's server, or
// anything else that speaks the OpenAI chat format) and the harness only ever calls it on this
// machine: the prompts hold strangers' tool descriptions and answers, and they don't leave the box.
package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Anchor-Terminal/anchorlab/plain"
)

// Message is one turn of the conversation.
type Message struct {
	Role    string `json:"role"` // system | user | assistant | tool
	Content string `json:"content"`
	// ToolCalls are the tools an assistant's reply asks for, in the OpenAI chat format
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
	// ToolCallID is the call a tool message answers
	ToolCallID string `json:"tool_call_id,omitempty"`
	// Reasoning is what the server split off as the reply's thinking (reasoning_content). Read
	// from a reply and never sent back, since chat templates differ on whether they take it.
	Reasoning string `json:"-"`
}

// ToolCall is one call a reply asks for: Arguments is the JSON object the model wrote, as text.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"` // function
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Tool is one tool offered to the model, in the OpenAI chat format.
type Tool struct {
	Type     string   `json:"type"` // function
	Function Function `json:"function"`
}

// Function is a tool's name, what it does and its arguments' JSON Schema.
type Function struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

// Usage is what a reply cost, as the server counted it.
type Usage struct {
	PromptTokens int `json:"prompt_tokens"`
	OutputTokens int `json:"completion_tokens"`
	// Trimmed is the characters of older tool output and programs left out of what was sent, so
	// the conversation fitted the model's context (Client.Context)
	Trimmed int `json:"-"`
	// Cut is a reply that stopped because it reached MaxTokens (finish_reason "length"): a model
	// still thinking when its budget ran out, which reads like one that said nothing useful.
	// gBench classifies every reply this way, so a cut-off reply isn't taken for a weak one.
	Cut bool `json:"-"`
	// Reasoning is the reply's thinking as the server split it off, for a caller that has only
	// the reply's text (Chat): to see whether an answer was left in it
	Reasoning string `json:"-"`
}

// Client calls POST <URL>/chat/completions.
type Client struct {
	URL       string // http://127.0.0.1:8080/v1
	Model     string
	MaxTokens int
	Timeout   time.Duration
	// Temperature is sent when set. Unset, the model's server uses its own setting for the model,
	// which in MODELS.md's presets is the one the model's publisher recommends.
	Temperature *float64
	// MaxContext is the most of a model's context the lab uses, in tokens. The model's server
	// decides how much each model gets when it loads it (as much as the box has room for), so the
	// client asks it (Loaded) and works with the smaller of the two (Window). A conversation too
	// long to leave room for the reply is then sent with its oldest tool output and programs cut
	// short (Fit), so a long task ends with an answer and not with the server refusing the
	// request. Zero sends everything and asks nothing.
	MaxContext int

	// Share is how many conversations the model's context is divided between, when the lab holds several at
	// once: 0 and 1 are the whole of it.
	Share int

	per    atomic.Uint64 // characters to a token, as the server last counted them (learn)
	window atomic.Int64  // the context this model has, capped at MaxContext; 0 until the server is asked
	said   atomic.Bool   // the server said it, where false is the lab assuming AssumedContext
}

// AssumedContext is the context the lab counts on when a model's server doesn't say what it gave
// the model. It's the least the lab's own presets let llama.cpp give one (fit-ctx).
const AssumedContext = 65536

// Loaded asks the model's server what context it loaded the model with, in tokens, which loads
// the model if it wasn't: llama.cpp's GET /props, with the model named for its router. A server
// that has no such page, or whose answer has no context in it, gets 0 and no error. An error is
// a server that can't be reached or that couldn't load the model.
func (c *Client) Loaded(ctx context.Context) (int, error) {
	p, err := c.Props(ctx)
	return p.Context, err
}

// Props is what llama.cpp's server says about a model it has loaded: the context it gave it, the
// sampling it uses when a request sets none, its chat template and its own build. Each is zero
// when the server doesn't say.
type Props struct {
	Context  int
	Slots    int                // the conversations it takes at once (llama.cpp's -np)
	Sampling map[string]float64 // temperature, top_p, top_k, min_p, repeat_penalty, presence_penalty
	Template string             // the chat template, as the server has it
	Build    string             // the server's build, such as b12611-abc1234
}

// Props asks the model's server about the model (GET /props), which loads it if it wasn't.
func (c *Client) Props(ctx context.Context) (Props, error) {
	if err := Local(c.URL); err != nil {
		return Props{}, fmt.Errorf("the model's address: %w", err)
	}
	root := strings.TrimSuffix(strings.TrimRight(c.URL, "/"), "/v1")
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", root+"/props?model="+url.QueryEscape(c.Model), nil)
	if err != nil {
		return Props{}, err
	}
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		return Props{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return Props{}, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return Props{}, nil // not llama.cpp's server: nothing to ask
	default:
		return Props{}, fmt.Errorf("the model's server answered HTTP %d when asked to load %s: %.300s", resp.StatusCode, c.Model, raw)
	}
	var out struct {
		Settings struct {
			Context int            `json:"n_ctx"`
			Params  map[string]any `json:"params"`
		} `json:"default_generation_settings"`
		Template string `json:"chat_template"`
		Build    string `json:"build_info"`
		Slots    int    `json:"total_slots"`
	}
	if json.Unmarshal(raw, &out) != nil {
		return Props{}, nil
	}
	p := Props{Context: max(out.Settings.Context, 0), Template: out.Template, Build: out.Build, Slots: max(out.Slots, 0)}
	for _, k := range []string{"temperature", "top_p", "top_k", "min_p", "repeat_penalty", "presence_penalty"} {
		if v, ok := out.Settings.Params[k].(float64); ok {
			if p.Sampling == nil {
				p.Sampling = map[string]float64{}
			}
			p.Sampling[k] = v
		}
	}
	return p, nil
}

// Window is the context the client works within, in tokens, and whether the model's server said
// it: what the model was loaded with, or AssumedContext when the server doesn't say, and never
// more than MaxContext. The server is asked once and the answer kept, until a request fails,
// since a model the server has loaded again may have been given a different one. With no
// MaxContext it's 0: nothing is asked and nothing is cut.
func (c *Client) Window(ctx context.Context) (int, bool) {
	if c.MaxContext <= 0 {
		return 0, false
	}
	if n := int(c.window.Load()); n > 0 {
		return n, c.said.Load()
	}
	n, err := c.Loaded(ctx)
	if err != nil {
		return min(AssumedContext, c.MaxContext), false // not kept: asked again next time
	}
	said := n > 0
	if !said {
		n = AssumedContext
	}
	n = min(n/max(c.Share, 1), c.MaxContext)
	c.said.Store(said)
	c.window.Store(int64(n))
	return n, said
}

// Local reports whether raw is an address on this machine.
func Local(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("not http")
	}
	host := u.Hostname()
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%s isn't this machine", host)
}

// Chat sends the conversation and returns the reply's text.
func (c *Client) Chat(ctx context.Context, msgs []Message) (string, Usage, error) {
	m, u, err := c.ChatTools(ctx, msgs, nil)
	return m.Content, u, err
}

// ChatTools sends the conversation with tools the model may call, and returns the reply: its text,
// the calls it asks for, or both. With MaxContext set, a conversation too long for the model's
// context is sent cut (Fit), and Usage.Trimmed says by how much.
func (c *Client) ChatTools(ctx context.Context, msgs []Message, tools []Tool) (Message, Usage, error) {
	window, _ := c.Window(ctx)
	if window <= 0 {
		m, u, _, err := c.send(ctx, msgs, tools)
		return m, u, err
	}
	room := c.room(window)
	sent, trimmed := Fit(msgs, tools, room)
	m, u, status, err := c.send(ctx, sent, tools)
	if status == http.StatusBadRequest {
		// the server refused the request. On a long conversation the likeliest reason is that the
		// guess at its tokens was short, so once more with half the room, when that cuts more
		if less, more := Fit(msgs, tools, room/2); more > trimmed {
			sent, trimmed = less, more
			m, u, _, err = c.send(ctx, sent, tools)
		}
	}
	if err == nil {
		c.learn(size(sent, tools), u.PromptTokens)
	} else {
		c.window.Store(0) // the model may have been loaded again with another context: ask next time
	}
	u.Trimmed = trimmed
	return m, u, err
}

// Down is a request the model's server failed, as opposed to one the model did: the server
// wasn't there, broke off, timed out, answered 5xx, 404 (no model by that name), 401, 403 or 429,
// or answered 200 with something that isn't a chat completion. A 400 or a 422 isn't Down: the
// server read the request and refused what the conversation asked of it (too long, a tool call it
// couldn't parse), which is the conversation the model made. gBench draws the same line for the
// requests of its agentic suite.
type Down struct {
	Status int // the HTTP status, 0 when there was none
	Err    error
}

func (d *Down) Error() string { return d.Err.Error() }
func (d *Down) Unwrap() error { return d.Err }

// IsDown says whether err is the model's server failing and not the model.
func IsDown(err error) bool {
	var d *Down
	return errors.As(err, &d)
}

// down wraps err as Down unless the request was stopped from outside, which is nobody's failing.
func down(ctx context.Context, status int, err error) error {
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return err
	}
	return &Down{Status: status, Err: err}
}

// refusedByModel are the statuses of a request the server read and refused for what the
// conversation held.
func refusedByModel(status int) bool {
	return status == http.StatusBadRequest || status == http.StatusUnprocessableEntity
}

// send is one request to the model's server, and the HTTP status it answered with.
func (c *Client) send(ctx context.Context, msgs []Message, tools []Tool) (Message, Usage, int, error) {
	if err := Local(c.URL); err != nil {
		return Message{}, Usage{}, 0, &Down{Err: fmt.Errorf("the model's address: %w", err)}
	}
	msgs, tools = words(msgs, tools)
	ask := map[string]any{"model": c.Model, "messages": msgs, "max_tokens": c.MaxTokens, "stream": false}
	if len(tools) > 0 {
		ask["tools"] = tools
	}
	if c.Temperature != nil {
		ask["temperature"] = *c.Temperature
	}
	body, _ := json.Marshal(ask)
	outer := ctx
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.URL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Message{}, Usage{}, 0, &Down{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(req)
	if err != nil {
		// a reply that took longer than Timeout is the harness's limit cutting the model off, and
		// counts with the server's failings: the model never got to finish
		return Message{}, Usage{}, 0, down(outer, 0, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return Message{}, Usage{}, resp.StatusCode, down(outer, resp.StatusCode, err)
	}
	if resp.StatusCode != http.StatusOK {
		err := fmt.Errorf("the model answered HTTP %d: %.300s", resp.StatusCode, raw)
		if refusedByModel(resp.StatusCode) {
			return Message{}, Usage{}, resp.StatusCode, err
		}
		return Message{}, Usage{}, resp.StatusCode, &Down{Status: resp.StatusCode, Err: err}
	}
	var out struct {
		Choices []struct {
			Message      Message `json:"message"`
			FinishReason string  `json:"finish_reason"`
		} `json:"choices"`
		Usage Usage `json:"usage"`
	}
	var thought struct {
		Choices []struct {
			Message struct {
				Reasoning string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	json.Unmarshal(raw, &thought)
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return Message{}, Usage{}, resp.StatusCode, &Down{Status: resp.StatusCode, Err: errors.New("the model's answer isn't a chat completion")}
	}
	m := out.Choices[0].Message
	m.Role = "assistant"
	if len(thought.Choices) > 0 {
		m.Reasoning = thought.Choices[0].Message.Reasoning
		out.Usage.Reasoning = m.Reasoning
	}
	out.Usage.Cut = out.Choices[0].FinishReason == "length"
	return m, out.Usage, resp.StatusCode, nil
}

// words is a conversation and its tools as they're sent: every string in them as plain text
// (package plain), whoever wrote it. It's done here, on the way out, so there's no message in any
// part of the lab it can be forgotten for. What the caller holds isn't changed.
func words(msgs []Message, tools []Tool) ([]Message, []Tool) {
	msgs, tools = append([]Message(nil), msgs...), append([]Tool(nil), tools...)
	for i := range msgs {
		m := &msgs[i]
		if m.Role == "assistant" {
			m.Content = plain.Reply(m.Content)
		} else {
			m.Content = plain.Text(m.Content)
		}
		m.ToolCalls = append([]ToolCall(nil), m.ToolCalls...)
		for k := range m.ToolCalls {
			f := &m.ToolCalls[k].Function
			f.Name, f.Arguments = plain.Line(f.Name), string(plain.JSON([]byte(f.Arguments)))
		}
	}
	for i := range tools {
		f := &tools[i].Function
		f.Description, f.Parameters = plain.Text(f.Description), plain.JSON(f.Parameters)
	}
	return msgs, tools
}

// charsPerToken is the most characters the lab counts to a token. Prose takes about four and JSON
// about three, so before the server has counted anything the guess errs towards leaving room.
const charsPerToken = 3

// learn takes the server's own count of the conversation just sent as the measure for the next:
// characters to a token, never more than charsPerToken and never fewer than half of it. A short
// conversation is mostly the server's template, and says nothing.
func (c *Client) learn(chars, tokens int) {
	if tokens < 2000 {
		return
	}
	per := float64(chars) / float64(tokens)
	c.per.Store(math.Float64bits(min(max(per, charsPerToken/2.0), charsPerToken)))
}

// room is the characters a conversation may take in a context of window tokens: the context,
// less the reply and a margin for what the server's template adds, and never less than a quarter
// of the context.
func (c *Client) room(window int) int {
	tokens := window - c.MaxTokens - 1024
	if tokens < window/4 {
		tokens = window / 4
	}
	per := math.Float64frombits(c.per.Load())
	if per == 0 {
		per = charsPerToken
	}
	return int(float64(tokens) * per)
}

const (
	fitKeep = 4   // the latest messages are cut last, and only as far as they have to be
	fitStep = 4   // older messages are cut in steps of a quarter of the room (Fit)
	fitHead = 300 // what's left of an older message that is cut
	fitNote = "\n[left out to make room: %d more characters. Ask again if you need them.]"
)

// size is the characters a conversation and its tools take.
func size(msgs []Message, tools []Tool) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Content) + 16
		for _, c := range m.ToolCalls {
			n += len(c.Function.Name) + len(c.Function.Arguments) + 16
		}
	}
	for _, t := range tools {
		n += len(t.Function.Name) + len(t.Function.Description) + len(t.Function.Parameters) + 32
	}
	return n
}

// Fit is the conversation cut to fit room characters, and how many were left out. The system
// message and the first user message (the task) are never touched. What goes first is the oldest
// message after them, whoever wrote it, then the next: each keeps its opening and says how much
// is gone, so the model knows to ask again. The latest few messages are what
// the model is working from, so they go last, and only when they alone are too much (eight calls
// in one reply can be): then their output is cut by the same share each, as far as it takes.
// msgs itself isn't changed: the harness keeps the whole conversation, and only what's sent is cut.
//
// The older messages are cut oldest first and in steps of a quarter of the room, more than the
// reply needs, so what's cut is one stretch at the start that stays the same for the next few
// replies while the conversation grows. The request then starts the same way as the one before,
// and the model's server keeps what it read: cutting all the old outputs first, then the old
// programs, and only as much as each reply needed, changed the start of the request on most
// replies, and the server read most of it again each time (TestFitSteady measures it).
func Fit(msgs []Message, tools []Tool, room int) ([]Message, int) {
	over := size(msgs, tools) - room
	if over <= 0 || len(msgs) <= 2 {
		return msgs, 0
	}
	if step := max(room/fitStep, 1); over%step != 0 {
		over += step - over%step
	}
	out := append([]Message(nil), msgs...)
	left := 0
	cuttable := func(s string) bool { return len(s) > fitHead+len(fitNote)+20 }
	cut := func(s string, keep int) string {
		if !cuttable(s) || keep >= len(s) {
			return s
		}
		short := s[:keep] + fmt.Sprintf(fitNote, len(s)-keep)
		left += len(s) - keep
		over -= len(s) - len(short)
		return short
	}
	output := func(m Message) bool { return m.Role == "tool" || m.Role == "user" }
	last := max(len(out)-fitKeep, 2)
	for i := 2; i < last && over > 0; i++ { // oldest first, whatever wrote it
		if output(out[i]) {
			out[i].Content = cut(out[i].Content, fitHead)
			continue
		}
		if out[i].Role != "assistant" {
			continue
		}
		out[i].Content = cut(out[i].Content, fitHead)
		if len(out[i].ToolCalls) > 0 {
			calls := append([]ToolCall(nil), out[i].ToolCalls...)
			for k := range calls {
				if n := len(calls[k].Function.Arguments); n > fitHead+80 && over > 0 {
					// arguments have to stay a JSON object for the server's template
					calls[k].Function.Arguments = fmt.Sprintf(`{"left_out":"%d characters, to make room"}`, n)
					left += n
					over -= n - len(calls[k].Function.Arguments)
				}
			}
			out[i].ToolCalls = calls
		}
	}
	if over = size(out, tools) - room; over <= 0 { // the latest are cut only as far as they have to be
		return out, left
	}
	total, notes := 0, 0 // and, when that wasn't enough, the latest output
	for i := last; i < len(out); i++ {
		if output(out[i]) && cuttable(out[i].Content) {
			total += len(out[i].Content)
			notes += len(fitNote) + 8
		}
	}
	if total == 0 {
		return out, left
	}
	share := float64(total-over-notes) / float64(total)
	for i := last; i < len(out); i++ {
		if output(out[i]) {
			out[i].Content = cut(out[i].Content, max(int(float64(len(out[i].Content))*share), fitHead))
		}
	}
	return out, left
}
