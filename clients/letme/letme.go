// Package letme asks letme.dev for the best tool for a job, by Anchor Terminal's published grades, and
// how to call it. One file, standard library only: copy it into a folder called letme, or import
// github.com/Anchor-Terminal/anchorlab/clients/letme. No key and no account.
//
//	var lm letme.Client
//	a, err := lm.Pick(ctx, "send an sms", letme.Filters{Keyless: true})
//	if err != nil { … }
//	fmt.Println(a.Pick.Slug, a.Pick.Endpoint, a.Why)
//	lm.Report(ctx, a, letme.Outcome{OK: true, Status: 200}) // after you've called it
//
// Set Client.Log to keep a record of every pick on your side, a JSON line each, with letme's signature on it.
//
// What an answer holds: https://letme.dev/llms.txt. Newest version: https://letme.dev/sdk/letme.go
// Tests: https://github.com/Anchor-Terminal/anchorlab/tree/main/clients/letme
//
// SPDX-License-Identifier: MIT
// Copyright 2026 Long Lunch Labs Limited
package letme

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Version is this file's.
const Version = "1.0.0"

// longestWait is the longest Retry-After waited through; a longer one is returned as the error.
const longestWait = 60 * time.Second

// Client asks letme. The zero value is ready to use, from several goroutines at once.
type Client struct {
	Base string       // "" is https://letme.dev
	HTTP *http.Client // nil is a client with a 20 second timeout
	Log  io.Writer    // when set, gets a JSON line for each Pick and About

	mu sync.Mutex
}

var defaultHTTP = &http.Client{Timeout: 20 * time.Second}

// Filters narrow the field before letme's rule runs. The zero value is every listing.
type Filters struct {
	Where    []string           `json:"where,omitempty"` // hosted, local, both, library, spec
	Kind     []string           `json:"kind,omitempty"`
	Auth     []string           `json:"auth,omitempty"`
	Pricing  []string           `json:"pricing,omitempty"`
	Not      []string           `json:"not,omitempty"`      // slugs to leave out, to fall back after a failure
	Keyless  bool               `json:"keyless,omitempty"`  // usable with no key of your own
	X402     string             `json:"x402,omitempty"`     // "yes": takes x402 payments
	Account  bool               `json:"account,omitempty"`  // you already have an account or a contract
	Max      *float64           `json:"max,omitempty"`      // the lead unit price in dollars, at most
	MinGrade string             `json:"minGrade,omitempty"` // this grade or better
	N        *int               `json:"n,omitempty"`        // how many alternatives; nil is 3
	Weights  map[string]float64 `json:"weights,omitempty"`  // your priorities by benchmark category
}

// Tool is a listing. Raw has every field letme sent, the connect snippets among them.
type Tool struct {
	Slug          string          `json:"slug"`
	Name          string          `json:"name"`
	Vendor        string          `json:"vendor"`
	Kind          string          `json:"kind"`
	Grade         string          `json:"grade"`
	Score         float64         `json:"score"`
	Auth          string          `json:"auth"`
	AuthNotes     string          `json:"authNotes"`
	Endpoint      string          `json:"endpoint"`
	Docs          string          `json:"docs"`
	PriceSummary  string          `json:"priceSummary"`
	AgentNotes    []string        `json:"agentNotes"`
	NothingToCall string          `json:"nothingToCall"`
	Raw           json.RawMessage `json:"-"`
}

// UnmarshalJSON keeps the listing whole in Raw.
func (t *Tool) UnmarshalJSON(b []byte) error {
	type plain Tool
	if err := json.Unmarshal(b, (*plain)(t)); err != nil {
		return err
	}
	t.Raw = bytes.Clone(b)
	return nil
}

// Answer is what letme said. Pick is nil when nothing fits the filters, and Tool is set for a slug.
type Answer struct {
	Capability   string          `json:"capability"`
	Pick         *Tool           `json:"pick"`
	Tool         *Tool           `json:"tool"`
	Why          string          `json:"why"`
	Alternatives []Tool          `json:"alternatives"`
	Ignored      string          `json:"ignored"` // parameters letme doesn't have
	ReportToken  string          `json:"reportToken"`
	Raw          json.RawMessage `json:"-"`
}

// Error is an answer that isn't a pick. Code is letme's (https://letme.dev/errors.json).
type Error struct {
	Status int
	Code   string
	Detail string
	Raw    []byte
}

func (e *Error) Error() string { return fmt.Sprintf("letme: %s (%d): %s", e.Code, e.Status, e.Detail) }

// Pick is the best tool for a job in words ("send an sms") or a capability id ("web.search").
func (c *Client) Pick(ctx context.Context, job string, f Filters) (*Answer, error) {
	body, err := json.Marshal(struct {
		Job string `json:"job"`
		Filters
	}{job, f})
	if err != nil {
		return nil, err
	}
	return c.answer(ctx, http.MethodPost, "/", body, job)
}

// About is one listing and how to call it, by its slug ("exa-mcp").
func (c *Client) About(ctx context.Context, slug string) (*Answer, error) {
	return c.answer(ctx, http.MethodGet, "/"+url.PathEscape(slug), nil, slug)
}

// Outcome is how a call to a pick went.
type Outcome struct {
	OK     bool          // it worked
	Status int           // the tool's HTTP status, when there was one
	Took   time.Duration // how long it took
}

// Report says how a call to a's pick went, and whether letme counted it.
func (c *Client) Report(ctx context.Context, a *Answer, o Outcome) (counted bool, err error) {
	if a == nil || a.Pick == nil {
		return false, fmt.Errorf("letme: the answer has no pick to report on")
	}
	body, err := json.Marshal(struct {
		Tool       string `json:"tool"`
		OK         bool   `json:"ok"`
		Token      string `json:"token"`
		Status     int    `json:"status,omitempty"`
		Ms         int64  `json:"ms,omitempty"`
		Capability string `json:"capability,omitempty"`
	}{a.Pick.Slug, o.OK, a.ReportToken, o.Status, o.Took.Milliseconds(), a.Capability})
	if err != nil {
		return false, err
	}
	b, _, err := c.ask(ctx, http.MethodPost, "/report", body)
	if err != nil {
		return false, err
	}
	var r struct {
		Counted bool `json:"counted"`
	}
	err = json.Unmarshal(b, &r)
	return r.Counted, err
}

func (c *Client) answer(ctx context.Context, method, path string, body []byte, asked string) (*Answer, error) {
	began := time.Now()
	b, h, err := c.ask(ctx, method, path, body)
	a := &Answer{Raw: b}
	if err == nil {
		err = json.Unmarshal(b, a)
	}
	c.keep(asked, body, a, h, began, err)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// ask sends a request, once more when letme says to wait and the wait is short.
func (c *Client) ask(ctx context.Context, method, path string, body []byte) ([]byte, http.Header, error) {
	base, hc := strings.TrimRight(c.Base, "/"), c.HTTP
	if base == "" {
		base = "https://letme.dev"
	}
	if hc == nil {
		hc = defaultHTTP
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "letme-go/"+Version)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := hc.Do(req)
		if err != nil {
			return nil, nil, err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		if err != nil {
			return nil, resp.Header, err
		}
		if resp.StatusCode < 400 {
			return b, resp.Header, nil
		}
		busy := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable
		if wait := retryAfter(resp.Header); busy && attempt == 0 && wait <= longestWait {
			select {
			case <-ctx.Done():
				return nil, resp.Header, ctx.Err()
			case <-time.After(wait):
				continue
			}
		}
		e := &Error{Status: resp.StatusCode, Code: "http_" + strconv.Itoa(resp.StatusCode), Raw: b}
		var v struct{ Error, Detail string }
		if json.Unmarshal(b, &v) == nil && v.Error != "" {
			e.Code, e.Detail = v.Error, v.Detail
		} else {
			e.Detail = string(b[:min(len(b), 200)])
		}
		return nil, resp.Header, e
	}
}

func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || n < 0 {
		n = 1
	}
	return time.Duration(n) * time.Second
}

func (c *Client) keep(asked string, body []byte, a *Answer, h http.Header, began time.Time, failed error) {
	if c.Log == nil {
		return
	}
	line := map[string]any{"at": began.UTC().Format(time.RFC3339), "asked": asked, "ms": time.Since(began).Milliseconds()}
	put := func(k, v string) {
		if v != "" {
			line[k] = v
		}
	}
	t := a.Pick
	if t == nil {
		t = a.Tool
	}
	if t != nil {
		put("slug", t.Slug)
		put("endpoint", t.Endpoint)
	}
	put("why", a.Why)
	line["status"] = http.StatusOK
	if failed != nil {
		put("error", failed.Error())
		delete(line, "status")
		if e, ok := failed.(*Error); ok {
			line["status"], line["error"] = e.Status, e.Code
		}
	}
	var f map[string]any
	if json.Unmarshal(body, &f) == nil {
		if delete(f, "job"); len(f) > 0 {
			line["filters"] = f
		}
	}
	put("digest", h.Get("Content-Digest"))
	put("signatureInput", h.Get("Signature-Input"))
	put("signature", h.Get("Signature"))
	if b, err := json.Marshal(line); err == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.Log.Write(append(b, '\n'))
	}
}
