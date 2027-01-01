package pen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Anchor-Terminal/anchorlab/gateway"
)

// Pen is the harness's end of one pen.
type Pen struct {
	conn io.ReadWriteCloser
	wmu  sync.Mutex

	mu      sync.Mutex
	waiting map[string]chan wire            // an op's answer
	calls   map[string]chan json.RawMessage // a request's answer, by its id as JSON
	gone    chan struct{}                   // the connection is over
	why     error
	exited  chan struct{} // the server that's running has ended
	exit    Exit
}

// Open starts using a pen on a connection to one.
func Open(conn io.ReadWriteCloser) *Pen {
	p := &Pen{conn: conn, waiting: map[string]chan wire{}, calls: map[string]chan json.RawMessage{}, gone: make(chan struct{}), exited: make(chan struct{})}
	go p.read()
	return p
}

// Close ends the pen, and the server with it.
func (p *Pen) Close() { p.conn.Close() }

var (
	errGone = errors.New("the pen ended")
	// ErrExited is a server that stopped while an answer was waited for.
	ErrExited = errors.New("the server ended")
)

func (p *Pen) read() {
	r := bufio.NewReaderSize(p.conn, 256<<10)
	for {
		m, err := readWire(r)
		if err != nil {
			p.mu.Lock()
			p.why = err
			p.mu.Unlock()
			close(p.gone)
			return
		}
		switch m.Op {
		case "out":
			p.heard([]byte(m.Line))
		case "exit":
			var x Exit
			json.Unmarshal(m.Body, &x)
			x.Signal, x.Stderr = clean(x.Signal, 40), clean(x.Stderr, maxStderr)
			p.mu.Lock()
			p.exit = x
			select {
			case <-p.exited:
			default:
				close(p.exited)
			}
			p.mu.Unlock()
		default:
			p.mu.Lock()
			c := p.waiting[m.Op]
			delete(p.waiting, m.Op)
			p.mu.Unlock()
			if c != nil {
				c <- m
			}
		}
	}
}

// heard is one message from the server: an answer to a request, or a request of its own, which gets
// the least answer there is.
func (p *Pen) heard(line []byte) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if json.Unmarshal(line, &m) != nil || len(m.ID) == 0 || len(m.ID) > 100 {
		return
	}
	if m.Method != "" {
		ans := `{"jsonrpc":"2.0","id":` + string(m.ID) + `,"error":{"code":-32601,"message":"not offered"}}`
		if m.Method == "ping" {
			ans = `{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":{}}`
		}
		go p.send(wire{Op: "in", Line: ans}) // the reader never waits for the writer
		return
	}
	p.mu.Lock()
	c := p.calls[string(m.ID)]
	delete(p.calls, string(m.ID))
	p.mu.Unlock()
	if c != nil {
		c <- append(json.RawMessage(nil), line...)
	}
}

func (p *Pen) send(m wire) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	p.wmu.Lock()
	defer p.wmu.Unlock()
	_, err = p.conn.Write(append(b, '\n'))
	return err
}

// ask sends an op and waits for the one that answers it.
func (p *Pen) ask(ctx context.Context, op string, body any, answer string, into any, more ...io.Reader) error {
	c := make(chan wire, 1)
	p.mu.Lock()
	p.waiting[answer] = c
	p.mu.Unlock()
	m := wire{Op: op}
	if body != nil {
		m.Body, _ = json.Marshal(body)
	}
	sent := make(chan error, 1)
	go func() {
		b, _ := json.Marshal(m)
		p.wmu.Lock()
		defer p.wmu.Unlock()
		_, err := p.conn.Write(append(b, '\n'))
		for _, r := range more {
			if err == nil {
				_, err = io.Copy(p.conn, r)
			}
		}
		sent <- err
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.gone:
			return errGone
		case err := <-sent:
			if err != nil {
				return err
			}
			sent = nil
		case m := <-c:
			if !m.OK {
				return &Refused{clean(m.Error, 400)}
			}
			if into != nil && json.Unmarshal(m.Body, into) != nil {
				return errors.New("the pen's answer can't be read")
			}
			return nil
		}
	}
}

// Refused is the pen saying no: an archive it can't unpack, a command that isn't there.
type Refused struct{ Why string }

func (r *Refused) Error() string { return r.Why }

// clean is a stranger's text as something to keep: printable, and no longer than that, its end kept.
func clean(s string, most int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return -1
	}, strings.ToValidUTF8(s, ""))
	if len(s) > most {
		s = strings.ToValidUTF8(s[len(s)-most:], "")
	}
	return s
}

// Versions asks what the pen has to run things with.
func (p *Pen) Versions(ctx context.Context) (v Versions, err error) {
	err = p.ask(ctx, "versions", nil, "versions", &v)
	v.Python, v.Glibc, v.Arch = clean(v.Python, 20), clean(v.Glibc, 20), clean(v.Arch, 20)
	return v, err
}

// Pack sends a package in. paths are its archives on this machine, in the order of files.
func (p *Pen) Pack(ctx context.Context, runtime, name, bin string, files []Archive, paths []string) (out Packed, err error) {
	if len(files) != len(paths) {
		return out, errors.New("archives and files that don't match")
	}
	var more []io.Reader
	for i, at := range paths {
		f, err := os.Open(at)
		if err != nil {
			return out, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return out, err
		}
		files[i].Size = st.Size()
		more = append(more, io.LimitReader(f, st.Size()))
	}
	err = p.ask(ctx, "pack", packBody{Runtime: runtime, Name: name, Bin: bin, Files: files}, "packed", &out, more...)
	if len(out.Commands) > 50 {
		out.Commands = out.Commands[:50]
	}
	for i, c := range out.Commands {
		if !commandOK.MatchString(c) {
			return out, errors.New("a command whose name isn't one")
		}
		out.Commands[i] = c
	}
	out.Readme = clean(out.Readme, maxReadme+100)
	return out, err
}

// Start starts the server, in place of the one that was running.
func (p *Pen) Start(ctx context.Context, s Start) error {
	p.mu.Lock()
	p.exited, p.exit, p.calls = make(chan struct{}), Exit{}, map[string]chan json.RawMessage{}
	p.mu.Unlock()
	return p.ask(ctx, "start", s, "started", nil)
}

// Stop ends it.
func (p *Pen) Stop(ctx context.Context) error { return p.ask(ctx, "stop", nil, "stopped", nil) }

// Look is what the server has done so far.
func (p *Pen) Look(ctx context.Context) (s Seen, err error) {
	err = p.ask(ctx, "look", nil, "seen", &s)
	if len(s.Names) > maxNames {
		s.Names = s.Names[:maxNames]
	}
	for i := range s.Names {
		s.Names[i] = clean(s.Names[i], 255)
	}
	known := DecoyWords()
	opened := s.Opened
	s.Opened = nil
	for _, w := range opened {
		if has(known, w) && !has(s.Opened, w) {
			s.Opened = append(s.Opened, w)
		}
	}
	return s, err
}

// Ended says how the server ended, false while it runs.
func (p *Pen) Ended() (Exit, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.exited:
		return p.exit, true
	default:
		return Exit{}, false
	}
}

// RoundTrip lets the harness's own MCP client talk to a server in a pen: a request's body goes in as a
// line, and the line that answers it comes back as the response. So a local server goes through the same
// code, checks and limits as a hosted one (gateway.OpenWith).
func (p *Pen) RoundTrip(req *http.Request) (*http.Response, error) {
	answer := func(code int, b []byte) *http.Response {
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Request: req, ContentLength: int64(len(b)),
			Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(b))}
	}
	if req.Body == nil || req.Method != "POST" {
		return answer(http.StatusMethodNotAllowed, nil), nil
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, maxOut+1))
	req.Body.Close()
	if err != nil || len(body) > maxOut {
		return nil, fmt.Errorf("a request over %d bytes: %w", maxOut, err)
	}
	var m struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	p.mu.Lock()
	exited := p.exited
	c := make(chan json.RawMessage, 1)
	if len(m.ID) > 0 {
		p.calls[string(m.ID)] = c
	}
	p.mu.Unlock()
	select {
	case <-exited:
		return nil, ErrExited
	default:
	}
	if err := p.send(wire{Op: "in", Line: string(body)}); err != nil {
		return nil, err
	}
	if len(m.ID) == 0 {
		return answer(http.StatusAccepted, nil), nil
	}
	defer func() {
		p.mu.Lock()
		delete(p.calls, string(m.ID))
		p.mu.Unlock()
	}()
	select {
	case b := <-c:
		return answer(http.StatusOK, b), nil
	case <-exited:
		select { // what it said last can have come with its end
		case b := <-c:
			return answer(http.StatusOK, b), nil
		case <-time.After(50 * time.Millisecond):
		}
		return nil, ErrExited
	case <-p.gone:
		return nil, errGone
	case <-req.Context().Done():
		return nil, req.Context().Err()
	}
}

// URL is the address RoundTrip's requests carry. Nothing is ever there.
func URL(slug string) string { return "https://" + slug + gateway.SealedHost + "/" }
