// Package gateway is the only part of the lab that talks to the tool being tested. The code a
// model writes runs with no network (package cell) and asks for a call by name; the gateway makes
// it, to the one address the listing gives, and measures it. So what a run may do to a stranger's
// server, and what a stranger's server may do to the lab, are both decided here and nowhere else:
//
//   - one endpoint a run, https only, at a public address (checked when the connection is made,
//     so a name that resolves to the lab's own model, the LAN or a cloud metadata address is
//     refused whatever DNS or a redirect says), and no redirects followed;
//   - a cap on every answer's size and time, on the calls a run makes and on how often;
//   - tools that say they change something, or are named like it, are never called;
//   - an address on the lab's own network isn't one it calls, public or not;
//   - no header, cookie or credential ever comes from the code or the model.
//
// The numbers in a result (calls, errors, latency) are counted here, not reported by the model.
package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Anchor-Terminal/anchorlab/answer"
	"github.com/Anchor-Terminal/anchorlab/plain"
)

// Limits bound one run against one server.
type Limits struct {
	MaxCalls    int           // tools/call requests a run may make
	MaxBody     int64         // bytes read of any one answer
	CallTimeout time.Duration // one request, connection included
	MinInterval time.Duration // between two requests to the server
	MaxArgs     int           // bytes of arguments in one call
	MaxText     int           // characters of a tool's answer handed back to the code
}

// DefaultLimits are the lab's (DESIGN.md, Numbers). MaxCalls is the least a run gets: a run on a
// server with many tools gets more (CallBudget).
var DefaultLimits = Limits{MaxCalls: 60, MaxBody: 4 << 20, CallTimeout: 60 * time.Second, MinInterval: 300 * time.Millisecond, MaxArgs: 64 << 10, MaxText: 32 << 10}

// MaxCallBudget is the most calls any run gets, however many tools a server lists.
const MaxCallBudget = 400

// CallBudget is the calls a run on a server gets: enough to try every tool the lab will call
// tries times with a few to spare, never fewer than the default and never more than
// MaxCallBudget. A limit that can't cover a server's tools measures the limit, not the tools.
func CallBudget(callable, tries int) int {
	n := callable*max(tries, 1) + 20
	return min(max(n, DefaultLimits.MaxCalls), MaxCallBudget)
}

// Tool is one tool as the server lists it.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Annotations *struct {
		ReadOnly    *bool `json:"readOnlyHint,omitempty"`
		Destructive *bool `json:"destructiveHint,omitempty"`
	} `json:"annotations,omitempty"`
	// Meta is the tool's _meta. The one key the lab reads is DryRunMeta.
	Meta map[string]json.RawMessage `json:"_meta,omitempty"`
}

// DryRunMeta is how a tool says it takes a dry run (DESIGN.md, "A change tool is called only in a
// dry run it declares"): "_meta": {"anchorterminal.com/dryRun": true}, and a boolean dryRun
// argument in its input schema. Called with dryRun: true, it checks the call as it would for real
// and answers with what it would have done, changing nothing. MCP has no dry run of its own.
const DryRunMeta = "anchorterminal.com/dryRun"

// DryRun says whether a tool the lab wouldn't otherwise call declares a dry run, so the lab can
// call it with dryRun: true, which the gateway sets itself on every call.
func DryRun(t Tool) bool {
	if ok, _ := changePolicy(t); ok {
		return false // a tool the lab calls anyway needs no dry run
	}
	var yes bool
	if raw, ok := t.Meta[DryRunMeta]; !ok || json.Unmarshal(raw, &yes) != nil || !yes {
		return false
	}
	var schema struct {
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	if json.Unmarshal(t.InputSchema, &schema) != nil {
		return false
	}
	return schema.Properties["dryRun"].Type == "boolean"
}

var protocolDate = regexp.MustCompile(`^20[0-9]{2}-[0-9]{2}-[0-9]{2}$`)

// mutating is how a tool that changes something tends to be named, for servers that don't say. A
// tool the server marks read-only is called whatever its name; one it marks destructive, or marks
// as not read-only, never is.
//
// The first list is refused wherever it is in a name. The second, words that are as often the name
// of a thing (get_archive, search_grants), only as a name's first word.
var mutating = regexp.MustCompile(`(?i)(^|[_.\-/])(create|delete|remove|update|write|send|submit|post|publish|pay|purchase|buy|order|book|cancel|transfer|deploy|execute|exec|run|insert|upsert|drop|invite|upload|edit|set|add|put|patch|register|subscribe|unsubscribe|email|sms|call|tweet|reply|comment|commit|push|merge|approve|sign|mint|swap|trade|withdraw|deposit|destroy|erase|wipe|purge|revoke|rename|reset|refund|modify|enable|disable|terminate|shutdown|reboot|restart|uninstall|overwrite|truncate|rollback|impersonate|logout|unassign|unstake)([_.\-/]|$)`)
var mutatingFirst = regexp.MustCompile(`(?i)^(install|grant|assign|move|save|close|share|message|notify|broadcast|trigger|import|ban|kill|stop|archive|unarchive|restore|charge|checkout|replace|stake|burn|vote|follow|unfollow|launch|schedule|lock|unlock|pin|unpin|mute|unmute|block|unblock)([_.\-/]|$)`)

var (
	wordStart = regexp.MustCompile(`([a-z0-9])([A-Z])`)   // sendEmail
	wordAfter = regexp.MustCompile(`([A-Z])([A-Z][a-z])`) // postHTTPMessage
	notWord   = regexp.MustCompile(`[^A-Za-z0-9_.\-/]+`)  // send email
)

// changes says whether a tool's name says it changes something, however it joins its words.
func changes(name string) bool {
	words := notWord.ReplaceAllString(name, "_")
	words = wordAfter.ReplaceAllString(wordStart.ReplaceAllString(words, "${1}_$2"), "${1}_$2")
	return mutating.MatchString(name) || mutating.MatchString(words) || mutatingFirst.MatchString(words)
}

// Callable says whether the lab calls this tool, and why not when it doesn't.
func Callable(t Tool) (bool, string) {
	if ok, why := changePolicy(t); !ok {
		if DryRun(t) {
			return true, ""
		}
		return false, why
	}
	return true, ""
}

// changePolicy is the rule for tools that change something, before any dry run is counted.
func changePolicy(t Tool) (bool, string) {
	if a := t.Annotations; a != nil {
		if a.Destructive != nil && *a.Destructive {
			return false, "the server marks it destructive"
		}
		if a.ReadOnly != nil {
			if *a.ReadOnly {
				return true, ""
			}
			// readOnlyHint false is the server saying the tool changes something, whatever it's
			// called: submit_review, file_issue, contact
			return false, "the server marks it as changing something"
		}
	}
	if changes(t.Name) {
		return false, "its name says it changes something"
	}
	return true, ""
}

// Call is one tools/call as the gateway saw it.
type Call struct {
	Tool string
	// ok | tool_error | rpc_error | http_error | auth (401 or 403: the server wants a key) | pay (402: it
	// wants to be paid) | timeout |
	// unreachable | too_big | incomplete (the answer broke off part way), for calls that were sent; refused | budget | keyed | unfit for calls that weren't
	// (keyed: the server has said twice it wants a key, so the lab stops asking it this run;
	// unfit: the arguments don't fit the tool's own input schema, and the call was held back, fits.go).
	// auth, pay and tool_error are also what an ordinary answer is when its body is only that (package answer)
	Status string
	HTTP   int
	Ms     int
	Req    int
	Resp   int
	DryRun bool // a change tool, called in the dry run it declares
	Cut    bool // the answer was longer than Limits.MaxText, and the program got the first part
	Left   int  // how many characters of the answer the program didn't get, when it was cut
	// Args is the arguments the call was asked for with, as the program sent them. They stay in
	// memory for the harness (the evaluation reads them to tell which listing a call was about)
	// and are never written to an event or a result: they're a model's words. The ones that worked are
	// kept in the state's works/, for the daily round to send to the same address (journal.Works).
	Args json.RawMessage
}

// Reply is what the code gets back for a call.
type Reply struct {
	OK    bool            `json:"ok"`
	Text  string          `json:"text,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
	Ms    int             `json:"ms"`
	// Cut is how many characters of the answer's text were left out, when it was longer than a
	// program is handed (Limits.MaxText): Text is the first part, and the program can ask for less
	Cut int `json:"cut,omitempty"`
}

// Session is one run's connection to one server.
type Session struct {
	URL      string
	Limits   Limits
	OnCall   func(Call) // told of every call as it finishes, for the journal
	Protocol string
	Server   string
	InitMs   int
	ListMs   int

	client    *http.Client
	ua        string
	sessionID string
	id        int
	reqURL    string      // URL, with a key in its query when the key goes there
	cred      *Credential // a key we were given for this server, nil for none
	secrets   [][]byte    // the key in the forms it might come back in, blanked from every answer
	api       *apiSpec    // set when the server is an HTTP API read from its OpenAPI document (openapi.go)

	mu    sync.Mutex
	last  time.Time
	tools map[string]Tool
	calls []Call
	held  map[string]int // calls held back for their arguments, by tool (HeldBack)

	asking bool // AskAll's calls are under way

	// ReadAnswers has a refusal marked as an ordinary answer counted as what it is (package answer). The
	// tests of listed servers set it. The evaluation's own calls to Anchor Terminal don't: there the
	// model reads the answer, and what it's marked for is its reading.
	ReadAnswers bool

	// Sealed says the server is this run's own copy, in a pen with nothing outside it to reach (package
	// pen), so every tool it has may be called for real: a file it deletes is one the lab made for it. Only
	// what runs servers in pens sets it, after the walls have been tried, and for any other address it does
	// nothing.
	Sealed bool
}

// SealedHost ends the address of a server in a pen. Nothing on the internet can have such a name (RFC 6761).
const SealedHost = ".pen.invalid"

func (s *Session) sealed() bool {
	u, err := url.Parse(s.URL)
	return s.Sealed && err == nil && strings.HasSuffix(u.Hostname(), SealedHost)
}

// spoke says whether the server has turned down a call to this tool in its own words.
func spoke(calls []Call, tool string) bool {
	for _, c := range calls {
		if c.Tool == tool && (c.Status == "tool_error" || c.Status == "rpc_error") {
			return true
		}
	}
	return false
}

// ErrStatus is why a session couldn't be opened, as a Result's status.
type ErrStatus struct {
	Status string // auth | pay | unreachable | refused | error
	Detail string
}

func (e *ErrStatus) Error() string { return e.Status + ": " + e.Detail }

// errNotPublic is the dialer's refusal.
var errNotPublic = errors.New("not a public address")

// allowLoopback is set by tests, whose servers are on 127.0.0.1.
var allowLoopback = false

// AllowLoopbackForTests lets sessions reach servers on this machine, which the tests' fake servers
// are, until restore is called. Nothing but tests may call it: on the lab box this machine is
// where the model listens. TestNothingAllowsLoopback holds the rest of the module to that.
func AllowLoopbackForTests() (restore func()) {
	allowLoopback = true
	return func() { allowLoopback = false }
}

// PublicAddr reports whether a is an address on the public internet: not this machine, not a
// private or link-local network, not a range reserved for something else, and not an IPv6 address
// that carries one of those inside it.
func PublicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(a) {
			return false
		}
	}
	if a.Is6() {
		b := a.As16()
		// 2000::/3 is all of IPv6 that's given out to anyone, and NAT64's prefix is the one way
		// outside it to the same internet
		if !nat64.Contains(a) && !given.Contains(a) {
			return false
		}
		// an IPv4 address inside NAT64 (64:ff9b::/96) or 6to4 (2002::/16) is judged as that address
		if nat64.Contains(a) {
			return PublicAddr(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
		}
		if sixToFour.Contains(a) {
			return PublicAddr(netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}))
		}
	}
	return true
}

var (
	given     = netip.MustParsePrefix("2000::/3")
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
	reserved  = func() []netip.Prefix {
		var out []netip.Prefix
		for _, s := range []string{
			"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
			"64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "3fff::/20", "fc00::/7", "fec0::/10",
		} {
			out = append(out, netip.MustParsePrefix(s))
		}
		return out
	}()
)

// guard runs when a connection is about to be made, after DNS, on the address itself.
func guard(network, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", errNotPublic, address)
	}
	if PublicAddr(ap.Addr()) && !ownNetwork(ap.Addr()) || (allowLoopback && ap.Addr().Unmap().IsLoopback()) {
		return nil
	}
	return fmt.Errorf("%w: %s", errNotPublic, ap.Addr())
}

// ownNetwork says whether an IPv6 address is on the network this machine is on. IPv6 gives every
// device in a building an address on the public internet, so PublicAddr can't tell a stranger's
// server from the lab's neighbour, and a name can resolve to either. Whatever shares the first 48
// bits with the address the lab would call from is taken for a neighbour: a home or an office is
// seldom given more, and where it's given less, the cost is a server at the same provider left untested.
func ownNetwork(a netip.Addr) bool {
	if a = a.Unmap(); !a.Is6() {
		return false
	}
	from, ok := localAddr(a)
	if !ok {
		return false
	}
	mine, err := from.Prefix(48)
	return err == nil && mine.Contains(a)
}

// localAddr is the address this machine would call a from. Nothing is sent: a UDP socket learns it
// when it's given somewhere to send to. A var for the tests.
var localAddr = func(a netip.Addr) (netip.Addr, bool) {
	c, err := net.DialUDP("udp6", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(a, 443)))
	if err != nil {
		return netip.Addr{}, false // no way there over IPv6, so the connection fails too
	}
	defer c.Close()
	from, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok {
		return netip.Addr{}, false
	}
	return from.AddrPort().Addr().WithZone(""), true
}

// dialer makes a connection, as net.Dialer.DialContext does.
type dialer func(ctx context.Context, network, address string) (net.Conn, error)

// ipv4First connects over IPv4 to any host that has an IPv4 address, and over IPv6 only to one that
// has none. A company that lets in only addresses it knows is told the one IPv4 address the lab
// calls from, and a call that went over IPv6 because the host has both would be turned away. A host
// whose IPv4 doesn't answer isn't tried over IPv6: that would be a call from an address nobody was told.
func ipv4First(dial dialer) dialer {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" {
			return dial(ctx, network, address)
		}
		c, err := dial(ctx, "tcp4", address)
		if err != nil && noIPv4(err) && ctx.Err() == nil {
			return dial(ctx, "tcp6", address)
		}
		return c, err
	}
}

// noIPv4 says a connection failed because the host has no IPv4 address: DNS has none for it, or the
// address is an IPv6 one.
func noIPv4(err error) bool {
	var dns *net.DNSError
	var addr *net.AddrError
	return errors.As(err, &dns) && dns.IsNotFound || errors.As(err, &addr)
}

// NewClient is the HTTP client every request to a server under test goes through.
func NewClient(timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 15 * time.Second, Control: guard}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                  nil, // never the environment's proxy
			DialContext:            ipv4First(d.DialContext),
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:    15 * time.Second,
			ResponseHeaderTimeout:  timeout,
			MaxResponseHeaderBytes: 64 << 10,
			MaxIdleConns:           2,
			IdleConnTimeout:        30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// CheckURL says whether raw is an address the lab will call at all: https, a host name and not an
// address, no credentials in it.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "https" && !(allowLoopback && u.Scheme == "http") {
		return errors.New("not https")
	}
	if u.User != nil {
		return errors.New("credentials in the address")
	}
	host := u.Hostname()
	if host == "" || len(raw) > 2048 {
		return errors.New("no host, or too long")
	}
	if a, err := netip.ParseAddr(host); err == nil && !(allowLoopback && a.IsLoopback()) {
		return errors.New("an address, not a name")
	}
	return nil
}

// Open connects to the MCP server at rawURL (Streamable HTTP), initialises and lists its tools.
func Open(ctx context.Context, rawURL, userAgent string, lim Limits) (*Session, []Tool, error) {
	return open(ctx, rawURL, userAgent, lim, NewClient(lim.CallTimeout), nil)
}

// Credential is a key we were given for one server, opened by the box from a sealed copy (package
// seal). The gateway sets it on every request to that server, and only that server: the session
// has one address, redirects aren't followed, and the key never goes in a call's arguments, a
// program's input or anything the model reads. If the server sends it back, it's blanked out of
// the answer before the program sees it.
type Credential struct {
	Header string // the header it goes in, with Value the whole value (a prefix such as "Bearer " included)
	Query  string // or the query parameter it goes in
	Value  string
	// Origin is the one https origin the key may go to, for an HTTP API: where its requests go is
	// read from a description on the internet, which can change (OpenAPIWithKey). An MCP server's is
	// the address it's opened at, and this is left empty.
	Origin string
}

// sendable says whether a key goes in one header or one query parameter, and nowhere else.
func (c *Credential) sendable() bool {
	return c != nil && c.Value != "" && (c.Header == "") != (c.Query == "")
}

// OpenWithKey is Open with a key for this server.
func OpenWithKey(ctx context.Context, rawURL, userAgent string, lim Limits, cred *Credential) (*Session, []Tool, error) {
	if !cred.sendable() {
		return nil, nil, &ErrStatus{"refused", "a key goes in one header or one query parameter"}
	}
	return open(ctx, rawURL, userAgent, lim, NewClient(lim.CallTimeout), cred)
}

// ClientToken swaps an OAuth client's id and secret for a token at tokenURL (client credentials),
// over the same client and address check as every call, for a server that wants a token rather
// than a key. The token is sent as Authorization: Bearer.
func ClientToken(ctx context.Context, tokenURL, clientID, clientSecret, scope, userAgent string, lim Limits) (*Credential, error) {
	if err := CheckURL(tokenURL); err != nil {
		return nil, err
	}
	form := url.Values{"grant_type": {"client_credentials"}}
	if scope != "" {
		form.Set("scope", scope)
	}
	ctx, cancel := context.WithTimeout(ctx, lim.CallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	req.SetBasicAuth(url.QueryEscape(clientID), url.QueryEscape(clientSecret))
	resp, err := NewClient(lim.CallTimeout).Do(req)
	if err != nil {
		return nil, errors.New("the token address didn't answer")
	}
	defer resp.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != 200 || json.Unmarshal(b, &tok) != nil || tok.AccessToken == "" || len(tok.AccessToken) > 8192 || !printable(tok.AccessToken) {
		return nil, fmt.Errorf("the token address answered HTTP %d without a token", resp.StatusCode)
	}
	if tok.TokenType != "" && !strings.EqualFold(tok.TokenType, "bearer") {
		return nil, errors.New("the token isn't a bearer token")
	}
	return &Credential{Header: "Authorization", Value: "Bearer " + tok.AccessToken}, nil
}

// secretForms is a key in the forms it's likely to come back in: the whole value, the part after a
// prefix such as "Bearer ", the name and password inside a Basic one, and each as JSON, an address
// and base64 would write it. The longest come first, so none is blanked in part.
func secretForms(raw string) (out [][]byte) {
	forms := []string{raw}
	if kind, after, ok := strings.Cut(raw, " "); ok {
		forms = append(forms, after)
		if b, err := base64.StdEncoding.DecodeString(after); err == nil && strings.EqualFold(kind, "basic") {
			forms = append(forms, string(b))
			if name, pass, ok := strings.Cut(string(b), ":"); ok {
				forms = append(forms, pass)
				if len(name) >= 16 { // the key itself, for an API that takes it as the name and no password
					forms = append(forms, name)
				}
			}
		}
	}
	seen := map[string]bool{}
	for _, f := range forms {
		j, _ := json.Marshal(f)
		q, p := url.QueryEscape(f), url.PathEscape(f)
		for _, w := range []string{f, string(j[1 : len(j)-1]), q, p, lowerHex(q), lowerHex(p),
			base64.RawStdEncoding.EncodeToString([]byte(f)), base64.RawURLEncoding.EncodeToString([]byte(f))} {
			if !seen[w] {
				seen[w] = true
				out = append(out, []byte(w))
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i]) > len(out[j]) })
	return out
}

var percent = regexp.MustCompile(`%[0-9A-F]{2}`)

// lowerHex is an escaped address with its escapes in small letters, as some servers write them.
func lowerHex(s string) string { return percent.ReplaceAllStringFunc(s, strings.ToLower) }

// redact blanks the key out of what a server sent, in the forms it's likely to come back in.
func (s *Session) redact(b []byte) []byte {
	for _, k := range s.secrets {
		if len(k) >= 4 && bytes.Contains(b, k) {
			b = bytes.ReplaceAll(b, k, []byte("[key]"))
		}
	}
	if len(s.secrets) > 0 && bytes.IndexByte(b, '\\') >= 0 {
		b = s.redactEscaped(b)
	}
	return b
}

// redactEscaped finds the key where it's written with backslashes: "sk\/live", "\u0073k/live", and either
// of them again inside a text that's JSON itself, which is how most tools answer. It looks for the key
// in b with every escape read and every other backslash left out, and blanks the bytes that said it.
func (s *Session) redactEscaped(b []byte) []byte {
	said := make([]byte, 0, len(b))  // b without its escapes
	from := make([]int32, 0, len(b)) // where each byte of said starts in b, with the backslashes before it
	for i := 0; i < len(b); {
		start := i
		for i < len(b) && b[i] == '\\' {
			i++
		}
		if i == len(b) {
			break
		}
		c, n := b[i], 1
		if i > start && c == 'u' && i+5 <= len(b) {
			if r, err := strconv.ParseUint(string(b[i+1:i+5]), 16, 16); err == nil && r < 0x80 {
				c, n = byte(r), 5
			}
		}
		said, from = append(said, c), append(from, int32(start))
		i += n
	}
	// where each form of the key is next, looked for again only once that's behind us: a server that
	// repeats the key a hundred thousand times mustn't cost a hundred thousand searches of the rest
	type form struct {
		key  []byte
		next int // len(said) for nowhere
	}
	var forms []form
	find := func(key []byte, at int) int {
		if i := bytes.Index(said[at:], key); i >= 0 {
			return at + i
		}
		return len(said)
	}
	for _, k := range s.secrets {
		if k = bytes.ReplaceAll(k, []byte{'\\'}, nil); len(k) >= 4 {
			forms = append(forms, form{k, find(k, 0)})
		}
	}
	var out []byte
	done := 0 // of b, copied or blanked
	for at := 0; ; {
		first, size := len(said), 0
		for i := range forms {
			f := &forms[i]
			if f.next < at {
				f.next = find(f.key, at)
			}
			if f.next < first || f.next == first && len(f.key) > size {
				first, size = f.next, len(f.key)
			}
		}
		if first == len(said) {
			break
		}
		out = append(append(out, b[done:from[first]]...), "[key]"...)
		if at = first + size; at < len(from) {
			done = int(from[at])
		} else {
			done = len(b)
		}
	}
	if done == 0 {
		return b
	}
	return append(out, b[done:]...)
}

// blank is redact for JSON, done to what its strings say and not to how they're written: JSON has
// many ways to write one character, and a key with a slash in it comes back from PHP as another
// string of bytes. What holds no key is left as it was.
func (s *Session) blank(raw json.RawMessage) json.RawMessage {
	if len(s.secrets) == 0 {
		return raw
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	if d.Decode(&v) != nil {
		return raw
	}
	found := false
	clean := func(t string) string {
		b := string(s.redact([]byte(t)))
		found = found || b != t
		return b
	}
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case string:
			return clean(x)
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, e := range x {
				out[clean(k)] = walk(e)
			}
			return out
		}
		return v
	}
	v = walk(v)
	if !found {
		return raw
	}
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if e.Encode(v) != nil {
		return json.RawMessage(`"[an answer with the key in it was left out]"`)
	}
	return bytes.TrimSpace(b.Bytes())
}

// OpenWith is Open over a client of the caller's. Only the bench may use it, with a client that
// answers from its own servers in this process (lab/bench): any other client would skip the
// address check NewClient makes. TestOpenWithOnlyInBench holds the module to that.
func OpenWith(ctx context.Context, rawURL, userAgent string, lim Limits, client *http.Client) (*Session, []Tool, error) {
	return open(ctx, rawURL, userAgent, lim, client, nil)
}

func open(ctx context.Context, rawURL, userAgent string, lim Limits, client *http.Client, cred *Credential) (*Session, []Tool, error) {
	if err := CheckURL(rawURL); err != nil {
		return nil, nil, &ErrStatus{"refused", err.Error()}
	}
	s := &Session{URL: rawURL, reqURL: rawURL, Limits: lim, client: client, ua: userAgent, tools: map[string]Tool{}, cred: cred}
	if cred != nil {
		if cred.Query != "" {
			u, _ := url.Parse(rawURL)
			q := u.Query()
			q.Set(cred.Query, cred.Value)
			u.RawQuery = q.Encode()
			s.reqURL = u.String()
		}
		s.secrets = secretForms(cred.Value)
	}
	start := time.Now()
	res, _, err := s.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "anchor-lab", "title": "Anchor Terminal lab", "version": "1"},
	})
	s.InitMs = int(time.Since(start).Milliseconds())
	if err != nil {
		return nil, nil, err
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	// MCP's versions are dates. The string goes into a header and into the result, so one that
	// isn't a date is the server not speaking the protocol
	if json.Unmarshal(res, &init) != nil || !protocolDate.MatchString(init.ProtocolVersion) {
		return nil, nil, &ErrStatus{"error", "initialize answered without a protocol version that's a date"}
	}
	s.Protocol, s.Server = init.ProtocolVersion, clip(init.ServerInfo.Name, 80)
	s.notify(ctx, "notifications/initialized")
	start = time.Now()
	var tools []Tool
	cursor := ""
	for page := 0; page < 10; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		res, _, err := s.rpc(ctx, "tools/list", params)
		if err != nil {
			return nil, nil, err
		}
		var list struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if json.Unmarshal(res, &list) != nil {
			return nil, nil, &ErrStatus{"error", "tools/list answered something that isn't a tool list"}
		}
		tools = append(tools, list.Tools...)
		if cursor = list.NextCursor; cursor == "" || len(tools) > 500 {
			break
		}
	}
	s.ListMs = int(time.Since(start).Milliseconds())
	tools = eachOnce(tools)
	for _, t := range tools {
		s.tools[t.Name] = t
	}
	return s, tools, nil
}

// maxTools is the most tools of one server the lab reads. The biggest lists it has met have a few
// hundred.
const maxTools = 2000

// eachOnce is a server's list with every name in it once. When a name is listed twice, a listing
// the lab wouldn't call is the one kept: the server says somewhere that the tool changes something.
func eachOnce(tools []Tool) []Tool {
	at := map[string]int{}
	out := tools[:0:0]
	for _, t := range tools {
		if i, twice := at[t.Name]; twice {
			if ok, _ := Callable(t); !ok {
				out[i] = t
			}
			continue
		}
		if len(out) == maxTools {
			break
		}
		at[t.Name] = len(out)
		out = append(out, t)
	}
	return out
}

// Close ends the session on the server, if it gave one. Best effort.
func (s *Session) Close() {
	if s.sessionID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if req, err := http.NewRequestWithContext(ctx, "DELETE", s.reqURL, nil); err == nil {
		s.headers(req)
		if resp, err := s.client.Do(req); err == nil {
			resp.Body.Close()
		}
	}
}

// Calls is every call so far.
func (s *Session) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

// CallTool makes one tools/call for the code in the cell. It never returns an error: what went
// wrong is in the Reply, for the code to read and try again, and in the Call, for the result.
func (s *Session) CallTool(ctx context.Context, name string, args json.RawMessage) Reply {
	c := Call{Tool: name, Req: len(args), Args: args}
	fail := func(status, msg string) Reply {
		c.Status = status
		s.record(c)
		return Reply{Error: msg, Ms: c.Ms}
	}
	t, known := s.tools[name]
	if !known {
		c.Tool = "" // a name the server never listed isn't written down as one of its tools
		return fail("refused", "no such tool on this server: "+clip(name, 96))
	}
	if ok, why := Callable(t); !ok && !s.sealed() {
		if s.api != nil {
			why = "it isn't a GET, or its name says it changes something, and the lab sends nothing that could"
		}
		return fail("refused", "the lab doesn't call this tool: "+why)
	}
	if len(args) > s.Limits.MaxArgs {
		return fail("refused", fmt.Sprintf("the arguments are %d bytes, and a call takes %d at most", len(args), s.Limits.MaxArgs))
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(args, &obj) != nil {
		return fail("refused", "the arguments have to be a JSON object")
	}
	if DryRun(t) && !s.sealed() {
		// a change tool is only ever called in its dry run, set here whatever the program sent
		if obj == nil {
			obj = map[string]json.RawMessage{}
		}
		// and the only one of its name: many servers read JSON's keys without minding their case,
		// Go's among them, and take the last, so a "dryrun": false beside it would undo it
		for k := range obj {
			if strings.EqualFold(k, "dryRun") {
				delete(obj, k)
			}
		}
		obj["dryRun"] = json.RawMessage("true")
		c.DryRun = true
	}
	s.mu.Lock()
	made := 0
	check := s.held[name] < HeldBack && !spoke(s.calls, name)
	for _, x := range s.calls {
		if Sent(x.Status) {
			made++
		}
	}
	s.mu.Unlock()
	// A server that lists its tools to anyone and then wants a key to run them answers every call
	// the same way. Two refusals and nothing that worked is enough to say so and stop: the rest of
	// the run's calls would only ask again.
	if s.Keyed() {
		return fail("keyed", "this server wants a key, or to be paid, to call its tools, and the lab has neither: stop calling it, and reply DONE")
	}
	if made >= s.Limits.MaxCalls {
		return fail("budget", fmt.Sprintf("this run has used its %d calls", s.Limits.MaxCalls))
	}
	if s.api != nil {
		return s.callAPI(ctx, c, name, obj)
	}
	// Arguments that don't fit the tool's own schema are the model's mistake, and it's told which
	// ones before the server is: the call isn't sent and isn't counted for or against the tool.
	// Twice a tool at most, and never after the server has turned a call to it down (HeldBack).
	if check {
		if why := Misfits(t.InputSchema, obj); len(why) > 0 {
			s.mu.Lock()
			if s.held == nil {
				s.held = map[string]int{}
			}
			s.held[name]++
			s.mu.Unlock()
			return fail("unfit", "not sent: the arguments don't fit this tool's input schema. "+strings.Join(why, ". ")+". Fix them and call again.")
		}
	}
	start := time.Now()
	res, meta, err := s.rpc(ctx, "tools/call", map[string]any{"name": name, "arguments": obj})
	c.Ms, c.HTTP, c.Resp = int(time.Since(start).Milliseconds()), meta.http, meta.bytes
	if err != nil {
		var es *ErrStatus
		status := "unreachable"
		if errors.As(err, &es) {
			status = map[string]string{"auth": "auth", "pay": "pay", "error": "rpc_error", "unreachable": "unreachable", "refused": "refused", "timeout": "timeout", "too_big": "too_big", "http": "http_error", "incomplete": "incomplete"}[es.Status]
		}
		return fail(status, Short(err.Error(), 600))
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if json.Unmarshal(res, &out) != nil {
		return fail("rpc_error", "the answer isn't a tool result")
	}
	var text strings.Builder
	for _, part := range out.Content {
		if part.Type == "text" {
			text.WriteString(part.Text)
			text.WriteByte('\n')
		} else {
			fmt.Fprintf(&text, "[%s content left out]\n", clip(part.Type, 20))
		}
	}
	full := strings.TrimSpace(text.String())
	r := Reply{OK: !out.IsError, Ms: c.Ms}
	if len(out.Structured) > 0 && len(out.Structured) <= s.Limits.MaxText {
		r.Data = out.Structured
	} else if full == "" && len(out.Structured) > 0 {
		// structured content too long to hand over, and no text beside it: its first part goes as
		// the text, so the program has something to read and knows how much is missing
		full = string(out.Structured)
	}
	r.Text, r.Cut = Head(full, s.Limits.MaxText)
	c.Cut, c.Left = r.Cut > 0, r.Cut
	c.Status = "ok"
	if out.IsError {
		c.Status = "tool_error"
		// the tool's own words, so the program (and the model reading what it printed) can see why
		// and try again with better arguments: the SDK documents Error as why it failed
		r.Error = "the tool answered with an error"
		if why := Short(strings.TrimSpace(text.String()), 2000); why != "" {
			r.Error += ": " + why
		}
	}
	if kind := s.kind(full, out.Structured); kind != answer.Real {
		c.Status = refusals[kind]
		if r.OK {
			r.OK, r.Error = false, "the call went through, and what came back isn't an answer: "+Short(first(full, string(out.Structured)), 2000)
		}
	}
	s.record(c)
	return r
}

// refusals are the statuses of a call whose answer is only a refusal, whatever it was marked as.
var refusals = map[answer.Kind]string{answer.Pay: "pay", answer.Key: "auth", answer.Failed: "tool_error"}

func (s *Session) kind(text string, data json.RawMessage) answer.Kind {
	if !s.ReadAnswers {
		return answer.Real
	}
	return answer.Read(text, data)
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Keyed says whether the server has shown it wants a key, or to be paid: two calls turned down for want of one and
// none that worked. From then on none of the run's calls is sent, so there's nothing left to try.
func (s *Session) Keyed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	auths := 0
	for _, x := range s.calls {
		switch x.Status {
		case "auth", "pay":
			auths++
		case "ok":
			return false
		}
	}
	return auths >= 2 && !s.asking
}

// AskAll makes one call to each of these tools, with no arguments, and says whether the server turned
// every one down for want of a key. It stops at the first that got any other answer. Unlike a
// program's calls, these go on past the second refusal: whether the third tool is open is the question.
// When the answer is no, the calls are forgotten, so a run that starts now starts clean.
func (s *Session) AskAll(ctx context.Context, tools []string) bool {
	s.setAsking(true)
	defer s.setAsking(false)
	for _, name := range tools {
		s.CallTool(ctx, name, nil)
		s.mu.Lock()
		last := s.calls[len(s.calls)-1].Status
		refused := last == "auth" || last == "pay"
		if !refused {
			s.calls, s.held = nil, nil
		}
		s.mu.Unlock()
		if !refused {
			return false
		}
	}
	return len(tools) > 0
}

func (s *Session) setAsking(on bool) {
	s.mu.Lock()
	s.asking = on
	s.mu.Unlock()
}

// Sent says whether a call with this status was sent to the server.
func Sent(status string) bool {
	return status != "refused" && status != "budget" && status != "keyed" && status != "unfit"
}

func (s *Session) record(c Call) {
	s.mu.Lock()
	s.calls = append(s.calls, c)
	s.mu.Unlock()
	if s.OnCall != nil {
		s.OnCall(c)
	}
}

type rpcMeta struct{ http, bytes int }

func (s *Session) headers(req *http.Request) {
	req.Header.Set("User-Agent", s.ua)
	req.Header.Set("Accept", "application/json, text/event-stream")
	if s.Protocol != "" {
		req.Header.Set("MCP-Protocol-Version", s.Protocol)
	}
	if s.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", s.sessionID)
	}
	if s.cred != nil && s.cred.Header != "" {
		req.Header.Set(s.cred.Header, s.cred.Value)
	}
}

func (s *Session) notify(ctx context.Context, method string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	s.wait()
	req, err := http.NewRequestWithContext(ctx, "POST", s.reqURL, bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	s.headers(req)
	if resp, err := s.client.Do(req); err == nil {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
	}
}

// wait keeps MinInterval between two requests to the server.
func (s *Session) wait() {
	s.mu.Lock()
	d := s.Limits.MinInterval - time.Since(s.last)
	s.last = time.Now()
	if d > 0 {
		s.last = s.last.Add(d)
	}
	s.mu.Unlock()
	if d > 0 {
		time.Sleep(d)
	}
}

// rpc sends one JSON-RPC request and returns its result. The answer is JSON or an event stream;
// either way no more than MaxBody of it is read.
func (s *Session) rpc(ctx context.Context, method string, params any) (json.RawMessage, rpcMeta, error) {
	s.id++
	id := s.id
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, rpcMeta{}, &ErrStatus{"refused", err.Error()}
	}
	s.wait()
	ctx, cancel := context.WithTimeout(ctx, s.Limits.CallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", s.reqURL, bytes.NewReader(body))
	if err != nil {
		return nil, rpcMeta{}, &ErrStatus{"refused", err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	s.headers(req)
	resp, err := s.client.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, errNotPublic):
			return nil, rpcMeta{}, &ErrStatus{"refused", "the name resolves to an address the lab doesn't call"}
		case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
			return nil, rpcMeta{}, &ErrStatus{"timeout", "no answer in " + s.Limits.CallTimeout.String()}
		}
		// a transport error can quote the address, and with it a key in the query
		return nil, rpcMeta{}, &ErrStatus{"unreachable", clip(string(s.redact([]byte(err.Error()))), 300)}
	}
	defer resp.Body.Close()
	meta := rpcMeta{http: resp.StatusCode}
	if id := resp.Header.Get("Mcp-Session-Id"); id != "" && s.sessionID == "" && len(id) <= 256 && printable(id) {
		s.sessionID = id
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, s.Limits.MaxBody+1))
	meta.bytes = len(raw)
	raw = s.redact(raw)
	if int64(len(raw)) > s.Limits.MaxBody {
		return nil, meta, &ErrStatus{"too_big", tooBig(s.Limits.MaxBody, resp.ContentLength)}
	}
	if err != nil && len(raw) == 0 {
		if isTimeout(err) || errors.Is(err, context.DeadlineExceeded) {
			return nil, meta, &ErrStatus{"timeout", "the answer stopped part way"}
		}
		return nil, meta, &ErrStatus{"unreachable", clip(err.Error(), 300)}
	}
	// A stream can end without its last chunk after the message is whole, and that message is
	// still the answer: the body is read on, and broken is set for the message reader, which
	// calls a message it can't finish incomplete rather than a protocol error.
	broken := err != nil
	// what the server said with an error status, cut short and made printable, so the model can read
	// "missing API key" or "invalid parameter x" rather than a bare number
	said := ""
	whole := []byte(s.blank(raw))
	if b := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, string(whole))); b != "" {
		said = ": " + Short(b, 400)
	}
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, meta, &ErrStatus{"auth", fmt.Sprintf("HTTP %d%s", resp.StatusCode, said)}
	case resp.StatusCode == http.StatusPaymentRequired:
		return nil, meta, &ErrStatus{"pay", "HTTP 402" + said}
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, meta, &ErrStatus{"error", fmt.Sprintf("HTTP %d, a redirect, which the lab doesn't follow", resp.StatusCode)}
	case resp.StatusCode >= 400:
		return nil, meta, &ErrStatus{"http", fmt.Sprintf("HTTP %d%s", resp.StatusCode, said)}
	}
	msg, ok := findResponse(raw, resp.Header.Get("Content-Type"), id)
	if !ok && broken {
		return nil, meta, &ErrStatus{"incomplete", fmt.Sprintf("the answer broke off after %d bytes, before the JSON-RPC answer was whole", len(raw))}
	}
	if !ok {
		return nil, meta, &ErrStatus{"error", "no JSON-RPC answer to the request in what came back"}
	}
	if msg.Error != nil {
		if msg.Error.Code == http.StatusPaymentRequired { // how x402 asks for payment over MCP
			return nil, meta, &ErrStatus{"pay", "JSON-RPC error 402: " + Short(string(s.redact([]byte(msg.Error.Message))), 300)}
		}
		return nil, meta, &ErrStatus{"error", fmt.Sprintf("JSON-RPC error %d: %s", msg.Error.Code, Short(string(s.redact([]byte(msg.Error.Message))), 300))}
	}
	return s.blank(msg.Result), meta, nil
}

type rpcMessage struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// findResponse picks the answer to request id out of a JSON body or an event stream's data lines.
func findResponse(body []byte, contentType string, id int) (rpcMessage, bool) {
	want := fmt.Sprint(id)
	match := func(b []byte) (rpcMessage, bool) {
		var m rpcMessage
		if json.Unmarshal(b, &m) != nil || (m.Result == nil && m.Error == nil) {
			return m, false
		}
		got := strings.Trim(string(m.ID), `"`)
		return m, got == want
	}
	if !strings.HasPrefix(strings.ToLower(contentType), "text/event-stream") {
		return match(body)
	}
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 64<<10), len(body)+1)
	var data []byte
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case bytes.HasPrefix(line, []byte("data:")):
			data = append(data, bytes.TrimPrefix(bytes.TrimPrefix(line, []byte("data:")), []byte(" "))...)
		case len(line) == 0 && len(data) > 0:
			if m, ok := match(data); ok {
				return m, true
			}
			data = data[:0]
		}
	}
	if len(data) > 0 {
		return match(data)
	}
	return rpcMessage{}, false
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func printable(s string) bool {
	for _, r := range s {
		if r < 0x21 || r > 0x7e {
			return false
		}
	}
	return true
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// Head is the first n characters of s, and how many were left out: 0 when s is whole.
func Head(s string, n int) (string, int) {
	if len(s) <= n {
		return s, 0 // no more bytes than n, so no more characters
	}
	seen := 0
	for i := range s {
		if seen == n {
			return s[:i], utf8.RuneCountInString(s[i:])
		}
		seen++
	}
	return s, 0
}

// Short is s cut to its first n characters with a note of how many were left out, for words a
// model reads: something cut short says that it was, and by how much.
func Short(s string, n int) string {
	head, left := Head(s, n)
	if left == 0 {
		return s
	}
	return head + fmt.Sprintf(" [cut here: %d more characters]", left)
}

// tooBig is what a program is told of an answer the lab stopped reading: the most it reads, and
// the answer's own size when the server said it.
func tooBig(limit, declared int64) string {
	if declared > limit {
		return fmt.Sprintf("the answer is %d bytes by the server's own count, and the lab reads %d at most: ask for less", declared, limit)
	}
	return fmt.Sprintf("the answer is over %d bytes, the most the lab reads, and the server didn't say how long it is: ask for less", limit)
}

// CutNote tells the model which of a program's calls had their answers cut short on the way to
// the program, and by how much: the program got the first part with nothing in it to say so, and
// the model only reads what the program printed. Empty when none was.
func CutNote(calls []Call, max int) string {
	var names []string
	left := map[string]int{}
	for _, c := range calls {
		if !c.Cut || c.Left <= 0 {
			continue
		}
		if _, seen := left[c.Tool]; !seen {
			names = append(names, c.Tool)
		}
		left[c.Tool] = c.Left // the latest call's, when a tool was cut more than once
	}
	if len(names) == 0 {
		return ""
	}
	parts := make([]string, 0, len(names))
	for i, n := range names {
		if i == 8 {
			parts = append(parts, fmt.Sprintf("and %d more tools", len(names)-i))
			break
		}
		parts = append(parts, fmt.Sprintf("%s (%d more characters)", clip(plain.Line(n), 96), left[n]))
	}
	return fmt.Sprintf("A program is handed the first %d characters of a tool's answer, and these were longer: %s. Their Result's Cut says by how much. Ask the tool for less: a smaller page, a limit, fewer fields.\n", max, strings.Join(parts, ", "))
}

// Percentile is the p-th percentile (0 to 100) of ms, 0 for none.
func Percentile(ms []int, p int) int {
	if len(ms) == 0 {
		return 0
	}
	s := append([]int(nil), ms...)
	sort.Ints(s)
	i := (len(s)*p + 99) / 100
	if i < 1 {
		i = 1
	}
	return s[i-1]
}
