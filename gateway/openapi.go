package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Anchor-Terminal/anchorlab/answer"
	"github.com/Anchor-Terminal/anchorlab/yaml"
)

// A plain HTTP API, tested the way an MCP server is. Over half of what Anchor Terminal lists is an
// API with no MCP server in front of it, and what an agent does with one is write a small
// integration from the API's own description. So the lab reads that description, an OpenAPI
// document, and hands the model each operation as a tool: its name, what it says it does, and its
// path and query parameters as the tool's arguments. A call is one request to the API, made here,
// under the same rules as a call to an MCP server: only the API's own address, the same pause
// between requests, the same limits on a run's calls and on an answer's size, and nothing that
// changes anything. For an API that last rule is the method: only GET is sent.
//
// The document is JSON or YAML. The YAML is read by the lab's own reader (package yaml) and carried
// on as JSON. What isn't here yet: a request with a body, a key, and header or cookie parameters.

// MaxSpec is how big an API's description may be. It's read once a run and a model never sees it
// whole, so it isn't held to the size of an answer, and the big ones are big: GitHub's was 11 MB
// in YAML and 14 MB in JSON on 22 November 2026.
const MaxSpec = 32 << 20

// maxSpecHops is how many times a description may send the lab on to another address.
const maxSpecHops = 3

// MaxOperations is how many of an API's GET operations a run offers a model, in the order the
// document's paths sort. A run's calls can't cover more, and a big API has hundreds.
const MaxOperations = 60

// maxParams is the parameters of one operation that are read, and maxParam the size of one. A
// description can point at the same parameter as often as it likes.
const (
	maxParams = 200
	maxParam  = 64 << 10
)

// getChanges is a GET that changes something all the same, by the first word of its name or by a
// whole part of its path: /account/delete, revokeToken. HTTP says there's no such thing, and there is.
var getChanges = regexp.MustCompile(`(?i)^(delete|remove|destroy|revoke|logout|signout|unsubscribe|cancel|reset|purge|terminate|deactivate|disable|restart|reboot|shutdown)([_.\-/]|$)`)

func changesByGet(id, path string) bool {
	if getChanges.MatchString(wordStart.ReplaceAllString(id, "${1}_$2")) {
		return true
	}
	for _, part := range strings.Split(path, "/") {
		if m := getChanges.FindString(part); m != "" && m == part {
			return true
		}
	}
	return false
}

// apiSpec is what a session keeps of an API's description.
type apiSpec struct {
	ops map[string]apiOp
	// All is every operation the document has, Reads the GET ones, and Offered the GET ones a
	// model is given (MaxOperations at most, the deprecated ones left out)
	All, Reads, Offered int
}

type apiOp struct {
	base   string // where its requests go, with no slash at the end
	path   string // as the document writes it: /pets/{petId}
	params []apiParam
}

type apiParam struct {
	Name     string
	In       string // path | query
	Required bool
}

// toolName is what a tool's name may look like in a result (journal.ToolName).
var toolName = regexp.MustCompile(`^[A-Za-z0-9_.:/-]{1,96}$`)

var notNameChar = regexp.MustCompile(`[^A-Za-z0-9]+`)

// IsAPI says whether the session is an HTTP API read from its description, not an MCP server.
func (s *Session) IsAPI() bool { return s.api != nil }

// Operations is how many operations the API's description has, how many of them are GET, and how
// many a model was offered. All zero for an MCP server.
func (s *Session) Operations() (all, reads, offered int) {
	if s.api == nil {
		return 0, 0, 0
	}
	return s.api.All, s.api.Reads, s.api.Offered
}

// rawHost serves the files of GitHub's repositories as they are.
const rawHost = "raw.githubusercontent.com"

// rawFile is the file itself for an address of GitHub's page about it: a listing often gives the
// page a person reads, github.com/owner/repo/blob/main/openapi.yaml, whose answer is HTML.
func rawFile(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" {
		return address
	}
	p := strings.SplitN(strings.TrimPrefix(u.EscapedPath(), "/"), "/", 4)
	if len(p) != 4 || p[2] != "blob" || p[0] == "" || p[1] == "" || !strings.Contains(p[3], "/") {
		return address
	}
	return "https://" + rawHost + "/" + p[0] + "/" + p[1] + "/" + p[3]
}

// OpenAPI opens an HTTP API from its OpenAPI document, in JSON or YAML, at specURL. base is where
// the API's requests go. Empty takes the document's first server, and a document with none means
// the address the document came from. The tools are the API's operations: every GET one, up to
// MaxOperations, and every other one marked as changing something, which the lab never calls.
func OpenAPI(ctx context.Context, specURL, base, userAgent string, lim Limits) (*Session, []Tool, error) {
	return openAPI(ctx, specURL, base, userAgent, lim, nil)
}

// ErrKeyElsewhere is an API whose description sends its requests somewhere the key we were given
// isn't for. Nothing was sent with the key.
var ErrKeyElsewhere = errors.New("the description sends the API's requests to another address than the one the key is sealed for")

// OpenAPIWithKey is OpenAPI with a key for this API. The key goes on the API's own requests and
// never on the one for its description, which is often on another host. It goes to cred.Origin and
// nowhere else: a description that names another address is ErrKeyElsewhere, for the caller to test
// the API without the key.
func OpenAPIWithKey(ctx context.Context, specURL, base, userAgent string, lim Limits, cred *Credential) (*Session, []Tool, error) {
	if !cred.sendable() || cred.Origin == "" {
		return nil, nil, &ErrStatus{"refused", "a key for an API goes in one header or one query parameter, to one address"}
	}
	return openAPI(ctx, specURL, base, userAgent, lim, cred)
}

// originOf is the scheme, host and port of an address, with https's own port left out, "" for none.
func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Host)
	if u.Scheme == "https" {
		host = strings.TrimSuffix(host, ":443")
	}
	return u.Scheme + "://" + host
}

func openAPI(ctx context.Context, specURL, base, userAgent string, lim Limits, cred *Credential) (*Session, []Tool, error) {
	specURL = rawFile(specURL)
	if err := CheckURL(specURL); err != nil {
		return nil, nil, &ErrStatus{"refused", err.Error()}
	}
	client := NewClient(lim.CallTimeout)
	start := time.Now()
	var resp *http.Response
	moved := false
	for hops := 0; ; hops++ {
		req, err := http.NewRequestWithContext(ctx, "GET", specURL, nil)
		if err != nil {
			return nil, nil, &ErrStatus{"refused", err.Error()}
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", "application/json, application/yaml, text/yaml, */*;q=0.5")
		if resp, err = client.Do(req); err != nil {
			if isTimeout(err) {
				return nil, nil, &ErrStatus{"timeout", "the description didn't answer in " + lim.CallTimeout.String()}
			}
			return nil, nil, &ErrStatus{"unreachable", clip(err.Error(), 300)}
		}
		// a description that moved is read where it went. The API's own calls still follow nothing
		to, err := resp.Location()
		if err != nil || resp.StatusCode/100 != 3 || hops == maxSpecHops {
			break
		}
		resp.Body.Close()
		specURL, moved = to.String(), true
		if err := CheckURL(specURL); err != nil {
			return nil, nil, &ErrStatus{"refused", "the description moved: " + err.Error()}
		}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxSpec+1))
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, nil, &ErrStatus{"auth", fmt.Sprintf("HTTP %d for the description", resp.StatusCode)}
	case resp.StatusCode != 200:
		return nil, nil, &ErrStatus{"error", fmt.Sprintf("HTTP %d for the description", resp.StatusCode)}
	case err != nil || len(raw) > MaxSpec:
		return nil, nil, &ErrStatus{"error", fmt.Sprintf("the description is over %d bytes, or stopped part way", MaxSpec)}
	}
	listMs := int(time.Since(start).Milliseconds())
	// JSON starts with a brace and is JSON. Anything else is read as YAML and carried on as JSON,
	// which takes in JSON with a byte order mark in front and YAML written in braces
	if first := bytes.TrimLeft(raw, " \t\r\n"); len(first) == 0 || first[0] != '{' || !json.Valid(raw) {
		converted, err := yaml.JSON(raw)
		if err != nil {
			return nil, nil, &ErrStatus{"error", "the description is neither JSON nor YAML the lab can read: " + clip(err.Error(), 200)}
		}
		raw = converted
	}

	var doc struct {
		OpenAPI json.RawMessage `json:"openapi"` // a string, or in YAML sometimes a bare 3.1
		Swagger json.RawMessage `json:"swagger"`
		Info    struct {
			Title string `json:"title"`
		} `json:"info"`
		Servers    []apiServer                           `json:"servers"`
		Host       string                                `json:"host"`     // Swagger 2
		BasePath   string                                `json:"basePath"` // Swagger 2
		Schemes    []string                              `json:"schemes"`  // Swagger 2
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Parameters map[string]json.RawMessage            `json:"parameters"` // Swagger 2
		Components struct {
			Parameters map[string]json.RawMessage `json:"parameters"`
		} `json:"components"`
	}
	version := ""
	if lenient(raw, &doc) {
		if version = bare(doc.OpenAPI); version == "" {
			version = bare(doc.Swagger)
		}
	}
	if version == "" || len(doc.Paths) == 0 {
		return nil, nil, &ErrStatus{"error", "not an OpenAPI document with paths in it"}
	}

	// where requests go: the address we were given, or the one the document names. An operation can
	// name its own (below), so a document whose own address is no use is only let go once no
	// operation has a better one
	at, err := url.Parse(specURL)
	if err != nil {
		return nil, nil, &ErrStatus{"refused", err.Error()}
	}
	lost := moved || at.Host == rawHost
	var baseErr error
	if base != "" {
		base = strings.TrimRight(base, "/")
		if err := CheckURL(base); err != nil {
			return nil, nil, &ErrStatus{"refused", "the API's address: " + err.Error()}
		}
	} else {
		servers := doc.Servers
		switch {
		case len(servers) > 0 && servers[0].URL != "":
		case doc.Host != "":
			scheme := "https"
			if len(doc.Schemes) > 0 && doc.Schemes[0] == "http" {
				scheme = "http"
			}
			servers = []apiServer{{scheme + "://" + doc.Host + doc.BasePath}}
		default:
			servers = []apiServer{{"/"}}
		}
		base, baseErr = serverAddress(servers, at, lost)
	}
	if cred != nil && base != "" && originOf(base) != originOf(cred.Origin) {
		return nil, nil, ErrKeyElsewhere
	}

	spec := &apiSpec{ops: map[string]apiOp{}}
	s := &Session{URL: base, reqURL: base, Limits: lim, client: client, ua: userAgent, tools: map[string]Tool{}, api: spec,
		Protocol: "openapi/" + clip(version, 12), Server: clip(doc.Info.Title, 80), ListMs: listMs}
	if !printable(s.Protocol) {
		s.Protocol = "openapi"
	}
	if cred != nil {
		s.cred, s.secrets = cred, secretForms(cred.Value)
	}
	if !isText(s.Server) || strings.ContainsAny(s.Server, "\r\n\t") {
		s.Server = ""
	}

	// a parameter is written out or points at one the document defines once
	param := func(raw json.RawMessage) (p struct {
		Ref         string          `json:"$ref"`
		Name        string          `json:"name"`
		In          string          `json:"in"`
		Required    bool            `json:"required"`
		Description string          `json:"description"`
		Schema      json.RawMessage `json:"schema"`
		Type        string          `json:"type"` // Swagger 2
	}, ok bool) {
		if len(raw) > maxParam || !lenient(raw, &p) {
			return p, false
		}
		if p.Ref != "" {
			name := p.Ref[strings.LastIndexByte(p.Ref, '/')+1:]
			def, found := doc.Components.Parameters[name]
			if !found {
				def, found = doc.Parameters[name]
			}
			if !found || len(def) > maxParam || !lenient(def, &p) {
				return p, false
			}
		}
		return p, p.Name != "" && (p.In == "path" || p.In == "query")
	}

	paths := make([]string, 0, len(doc.Paths))
	for p := range doc.Paths {
		if strings.HasPrefix(p, "/") { // and not an x- extension beside the paths
			paths = append(paths, p)
		}
	}
	sort.Strings(paths)
	var tools []Tool
	yes, no := true, false
	numbered := map[string]int{} // the last number given to a name more than one operation has
	for _, path := range paths {
		item := doc.Paths[path]
		var shared []json.RawMessage
		json.Unmarshal(item["parameters"], &shared)
		var itemServers []apiServer
		json.Unmarshal(item["servers"], &itemServers)
		for _, method := range []string{"get", "post", "put", "patch", "delete"} {
			rawOp, ok := item[method]
			if !ok {
				continue
			}
			var op struct {
				ID          string            `json:"operationId"`
				Summary     string            `json:"summary"`
				Description string            `json:"description"`
				Deprecated  bool              `json:"deprecated"`
				Parameters  []json.RawMessage `json:"parameters"`
				Servers     []apiServer       `json:"servers"`
			}
			if !lenient(rawOp, &op) {
				continue
			}
			spec.All++
			read := method == "get"
			opBase := base
			if read {
				spec.Reads++
				if op.Deprecated || spec.Offered >= MaxOperations {
					continue
				}
				// an operation's own address comes before its path's, and that before the document's
				own := op.Servers
				if len(own) == 0 {
					own = itemServers
				}
				if len(own) > 0 {
					opBase = ownAddress(own, at, lost, base)
				}
				if opBase == "" || (cred != nil && originOf(opBase) != originOf(cred.Origin)) {
					// nowhere the lab can send it, or somewhere the key we were given may not go
					continue
				}
				spec.Offered++
			}
			name := op.ID
			if !toolName.MatchString(name) {
				name = clip(method+"_"+strings.Trim(notNameChar.ReplaceAllString(path, "_"), "_"), 90)
			}
			for try := name; ; {
				if _, taken := s.tools[name]; !taken {
					break
				}
				numbered[try] = max(numbered[try]+1, 2)
				name = fmt.Sprintf("%s_%d", try, numbered[try])
			}
			what := strings.TrimSpace(op.Summary)
			if what == "" {
				what = strings.TrimSpace(op.Description)
			}
			t := Tool{Name: name, Description: strings.TrimSpace(strings.ToUpper(method) + " " + path + ". " + clip(what, 600))}
			t.Annotations = &struct {
				ReadOnly    *bool `json:"readOnlyHint,omitempty"`
				Destructive *bool `json:"destructiveHint,omitempty"`
			}{ReadOnly: &no}
			if read && !changesByGet(op.ID, path) {
				t.Annotations.ReadOnly = &yes
				props, required := map[string]any{}, []string{}
				ao := apiOp{base: opBase, path: path}
				seen := map[string]bool{}
				// the operation's own parameters come before the path's, and win a name both have
				given := append(append([]json.RawMessage{}, op.Parameters...), shared...)
				if len(given) > maxParams {
					given = given[:maxParams]
				}
				for _, raw := range given {
					p, ok := param(raw)
					if !ok || seen[p.In+" "+p.Name] || (cred != nil && p.In == "query" && p.Name == cred.Query) {
						continue // the last is where the key goes, which the gateway fills in and no model is asked for
					}
					seen[p.In+" "+p.Name] = true
					prop := map[string]any{}
					if json.Unmarshal(p.Schema, &prop) != nil || len(prop) == 0 {
						prop = map[string]any{"type": "string"}
						if p.Type != "" {
							prop["type"] = p.Type
						}
					}
					prop["description"] = strings.TrimSpace("In the " + p.In + ". " + clip(p.Description, 300))
					props[p.Name] = prop
					if p.Required || p.In == "path" {
						required = append(required, p.Name)
					}
					ao.params = append(ao.params, apiParam{Name: p.Name, In: p.In, Required: p.Required || p.In == "path"})
				}
				sort.Strings(required)
				t.InputSchema, _ = json.Marshal(map[string]any{"type": "object", "properties": props, "required": required})
				spec.ops[name] = ao
			}
			s.tools[name] = t
			tools = append(tools, t)
		}
	}
	if spec.Reads == 0 {
		return nil, nil, &ErrStatus{"error", "the description has no GET operation, and the lab sends nothing else"}
	}
	if base == "" {
		if spec.Offered == 0 {
			return nil, nil, baseErr
		}
		for _, t := range tools { // the first operation's own address stands for the API's
			if op, ok := spec.ops[t.Name]; ok {
				s.URL, s.reqURL = op.base, op.base
				break
			}
		}
	}
	return s, tools, nil
}

// apiServer is an address a description gives for an API, or for one path or operation of it.
type apiServer struct {
	URL string `json:"url"`
}

// serverAddress is the first of a description's addresses the lab can send requests to, with no
// slash at the end, or why there's none, in the first one's case. An address may be relative to
// where the description is (at), but not when that's GitHub's copy of the file or somewhere it moved
// to (lost), a documentation site as a rule: every call would go there, and its 404s would be the
// API's.
func serverAddress(servers []apiServer, at *url.URL, lost bool) (string, error) {
	var first error
	for _, sv := range servers {
		addr, err := func() (string, error) {
			if strings.ContainsAny(sv.URL, "{}") {
				return "", &ErrStatus{"error", "the description's server address has variables in it: give the API's address"}
			}
			ref, err := url.Parse(sv.URL)
			if err != nil {
				return "", &ErrStatus{"refused", "the API's address: " + err.Error()}
			}
			if ref.Host == "" && lost {
				return "", &ErrStatus{"error", "the description doesn't say where the API is: give the API's address"}
			}
			addr := strings.TrimRight(at.ResolveReference(ref).String(), "/")
			if err := CheckURL(addr); err != nil {
				return "", &ErrStatus{"refused", "the API's address: " + err.Error()}
			}
			return addr, nil
		}()
		if err == nil {
			return addr, nil
		}
		if first == nil {
			first = err
		}
	}
	return "", first
}

// ownAddress is serverAddress for a path or an operation that names its own. A relative one in a
// document that's lost is read against the API's own address, base, which is all it can mean there.
func ownAddress(servers []apiServer, at *url.URL, lost bool, base string) string {
	if u, err := url.Parse(base); lost && base != "" && err == nil {
		at, lost = u, false
	}
	addr, _ := serverAddress(servers, at, lost)
	return addr
}

// callAPI sends one GET to the API for an operation, with args as its path and query parameters.
// A call the lab can't build (a parameter missing, or one the operation doesn't take) counts as an
// attempt that failed, like one the API turned down, so the program reads why and tries again.
func (s *Session) callAPI(ctx context.Context, c Call, name string, args map[string]json.RawMessage) Reply {
	fail := func(status, msg string) Reply {
		c.Status = status
		s.record(c)
		return Reply{Error: msg, Ms: c.Ms}
	}
	op := s.api.ops[name]
	path, query := op.path, url.Values{}
	takes := make([]string, 0, len(op.params))
	known := map[string]bool{}
	for _, p := range op.params {
		takes = append(takes, p.Name)
		known[p.Name] = true
		raw, given := args[p.Name]
		if !given || string(raw) == "null" {
			if p.Required {
				return fail("tool_error", fmt.Sprintf("the %s parameter %q is required", p.In, p.Name))
			}
			continue
		}
		vals, ok := paramValues(raw)
		if !ok {
			return fail("tool_error", fmt.Sprintf("the parameter %q has to be a string, a number, true or false, or a list of those", p.Name))
		}
		if p.In == "path" {
			v := strings.Join(vals, ",")
			if v == "" || v == "." || v == ".." {
				// the one value escaping leaves whole that an address reads as somewhere else
				return fail("tool_error", fmt.Sprintf("the path parameter %q can't be empty, . or ..", p.Name))
			}
			path = strings.ReplaceAll(path, "{"+p.Name+"}", url.PathEscape(v))
			continue
		}
		for _, v := range vals {
			query.Add(p.Name, v)
		}
	}
	for arg := range args {
		if !known[arg] {
			return fail("tool_error", fmt.Sprintf("this operation has no parameter %q; it takes: %s", clip(arg, 60), strings.Join(takes, ", ")))
		}
	}
	if strings.ContainsAny(path, "{}") {
		return fail("tool_error", "the path still has a parameter with no value: "+clip(path, 200))
	}
	target := op.base + path
	if s.cred != nil && s.cred.Query != "" {
		query.Set(s.cred.Query, s.cred.Value)
	}
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return fail("tool_error", "the lab couldn't build that request")
	}
	req.Header.Set("User-Agent", s.ua)
	req.Header.Set("Accept", "application/json")
	if s.cred != nil && s.cred.Header != "" {
		req.Header.Set(s.cred.Header, s.cred.Value)
	}
	s.wait()
	start := time.Now()
	resp, err := s.client.Do(req)
	c.Ms = int(time.Since(start).Milliseconds())
	if err != nil {
		if isTimeout(err) {
			return fail("timeout", "no answer in "+s.Limits.CallTimeout.String())
		}
		// a transport error can quote the address, and with it a key in the query
		return fail("unreachable", clip(string(s.redact([]byte(err.Error()))), 300))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, s.Limits.MaxBody+1))
	c.Ms, c.HTTP, c.Resp = int(time.Since(start).Milliseconds()), resp.StatusCode, len(body)
	full := int64(len(body)) > s.Limits.MaxBody // by what came, before a key in it is blanked
	body = s.redact(body)
	switch {
	case err != nil && (isTimeout(err) || errors.Is(err, context.DeadlineExceeded)):
		return fail("timeout", "the answer stopped part way")
	case full:
		return fail("too_big", tooBig(s.Limits.MaxBody, resp.ContentLength))
	case err != nil:
		// the connection broke before the body was whole (it declared more bytes than came, or the
		// stream ended in the middle). What came is kept out of the answer: half a document isn't
		// the operation working, whatever its status said
		return fail("incomplete", fmt.Sprintf("the answer broke off after %d bytes (HTTP %d)", len(body), resp.StatusCode))
	}
	if json.Valid(body) {
		body = s.blank(body)
	}
	text := strings.TrimSpace(string(body))
	if !isText(text) {
		text = "[an answer that isn't text was left out]"
	}
	switch code := resp.StatusCode; {
	case code >= 200 && code < 300:
	case code == 401 || code == 403:
		if s.cred != nil { // it has one: what the API says is what's wrong with it, or what it doesn't cover
			return fail("auth", fmt.Sprintf("HTTP %d with the key we were given: %s", code, Short(text, 400)))
		}
		return fail("auth", fmt.Sprintf("HTTP %d: the API wants a key", code))
	case code == 402:
		return fail("pay", "HTTP 402: the API wants to be paid")
	case code == 429 || code >= 500:
		// the API is busy or broken, which no better argument would change: it isn't the
		// program's error to fix (tool_error), and gBench counts a 429 as the server's too
		return fail("http_error", fmt.Sprintf("HTTP %d: %s", code, Short(text, 2000)))
	default:
		// the API's own words, so the program can see why and try again with better parameters
		return fail("tool_error", fmt.Sprintf("HTTP %d: %s", code, Short(text, 2000)))
	}
	r := Reply{OK: true, Ms: c.Ms}
	r.Text, r.Cut = Head(text, s.Limits.MaxText)
	c.Status, c.Cut, c.Left = "ok", r.Cut > 0, r.Cut
	if kind := s.kind(text, nil); kind != answer.Real {
		return fail(refusals[kind], "the call went through, and what came back isn't an answer: "+Short(text, 2000))
	}
	if len(body) <= s.Limits.MaxText && json.Valid(body) {
		r.Data = body
	}
	s.record(c)
	return r
}

// lenient reads JSON into v and lets a value of the wrong kind pass: a description written by
// hand, in YAML most of all, has a number where a string belongs often enough, and the rest of
// the document is still good.
func lenient(data []byte, v any) bool {
	err := json.Unmarshal(data, v)
	var kind *json.UnmarshalTypeError
	return err == nil || errors.As(err, &kind)
}

// bare is a JSON string's text, or a number's as it's written.
func bare(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	if t := strings.TrimSpace(string(raw)); t != "null" && !strings.ContainsAny(t, "{[\"") {
		return t
	}
	return ""
}

// isText says whether an answer is text a program can read: valid UTF-8 with no control
// characters but the ones text has.
func isText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

// paramValues is a parameter's value as the text a path or a query takes: one value, or a list's.
func paramValues(raw json.RawMessage) ([]string, bool) {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		list = []json.RawMessage{raw}
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		var s string
		switch {
		case json.Unmarshal(v, &s) == nil:
			out = append(out, s)
		case len(v) > 0 && (v[0] == '{' || v[0] == '['):
			return nil, false
		default:
			out = append(out, string(v)) // a number, true or false, as written
		}
	}
	return out, len(out) > 0
}
