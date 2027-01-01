// Package local tests the servers that are made to run on their user's own machine. Most of the servers
// an agent is given are programs: a package from npm or PyPI that somebody's computer starts, with
// that person's files and keys in reach. They have no address to call, so nobody who only calls
// addresses can say whether they work.
//
// The lab starts each one in a pen (package pen): a copy of it, sealed off, with a made-up home folder and no
// network. What it takes to start one and what to ask of it are in its own README, in words, so the
// lab's model works that out once (Make) and it's kept as a recipe. The test itself (Lab.Test) goes by the
// recipe and asks no model anything, so it's the same test every time, and a new version of a package is put
// through what the one before went through.
//
// Four things happen to a package, in this order, and each in a place of its own:
//
//	worked out  package pkgs reads the registry's data and picks the files, as npm or pip would
//	fetched     the files, from the registry alone, each checked by its hash. Nothing is run
//	opened      in a pen, which has no network
//	run         there, and the pen is gone after
package local

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/pen"
	"github.com/Anchor-Terminal/anchorlab/pkgs"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// Version names a result's format. What a field means doesn't change without a new one.
const Version = "anchor-lab-local/1"

// What a test found (Result.Status).
const (
	Works     = "works"      // it started and listed its tools
	NoStart   = "no-start"   // it didn't, whatever was tried
	Needs     = "needs"      // nor could it here: it's no use without what Why says
	NoPackage = "no-package" // there was nothing to start, for the reason in Why
)

// Why a server didn't start (Result.Why), beside the words of package pkgs for one there's nothing to start of.
const (
	Exited  = "exited"  // it ended before it had listed its tools
	Crashed = "crashed" // the same, by a signal: a crash, or more memory than a pen has
	Silent  = "silent"  // it ran and didn't answer
	Garbled = "garbled" // it answered with something that isn't MCP
	Empty   = "empty"   // it listed no tools

	Service  = "service"  // another program or a service to talk to: a database, its own cloud
	Login    = "login"    // somebody to sign in, or a real key
	Platform = "platform" // a system or a device a pen isn't: a Mac, a phone, a screen
	Other    = "other"
)

// What a call did (Calls).
const (
	Right    = "right"    // it answered, with everything in it that a right answer has to have
	Differs  = "differs"  // it answered, and something of that wasn't there
	Answered = "answered" // it answered, and nothing could be said beforehand about what's right
	Offline  = "offline"  // it failed for want of a network
	Failed   = "failed"   // it failed for another reason
	NoReply  = "silent"   // it didn't answer in time
	Died     = "crashed"  // the server ended
)

// What it did with a call that had none of the arguments it says it needs (Result.Bad).
const (
	BadRefused = "refused" // as it should
	BadTaken   = "taken"   // it answered as if nothing was wrong
)

// Calls is how many of a test's calls did each thing.
type Calls struct {
	Made     int `json:"made"`
	Right    int `json:"right,omitempty"`
	Differs  int `json:"differs,omitempty"`
	Answered int `json:"answered,omitempty"`
	Offline  int `json:"offline,omitempty"`
	Failed   int `json:"failed,omitempty"`
	Silent   int `json:"silent,omitempty"`
	Crashed  int `json:"crashed,omitempty"`
}

func (c *Calls) add(was string) {
	c.Made++
	switch was {
	case Right:
		c.Right++
	case Differs:
		c.Differs++
	case Answered:
		c.Answered++
	case Offline:
		c.Offline++
	case Failed:
		c.Failed++
	case NoReply:
		c.Silent++
	case Died:
		c.Crashed++
	}
}

// Result is what one test found: numbers, and words from the lists here. Names the server looked up,
// what it wrote and what a model said about it stay on the box.
type Result struct {
	V        string    `json:"v"`
	Slug     string    `json:"slug"`
	Registry string    `json:"registry"`
	Package  string    `json:"package"`
	Version  string    `json:"version,omitempty"`
	On       string    `json:"on,omitempty"` // what it ran on: "node 26.15.1", "python 3.13.5"
	Ended    time.Time `json:"ended"`
	Harness  string    `json:"harness"`
	Status   string    `json:"status"`
	Why      string    `json:"why,omitempty"`
	// By is who worked out how it's started: listing, as its page on Anchor Terminal says, or model
	By       string `json:"by,omitempty"`
	Settings int    `json:"settings,omitempty"` // that it was given to start, with made-up values

	Packages int   `json:"packages,omitempty"` // it brings, itself included
	Scripts  int   `json:"scripts,omitempty"`  // of them that run something of their own while they're installed
	Old      int   `json:"old,omitempty"`      // of them that their authors say not to use any more
	Fetched  int64 `json:"fetched,omitempty"`  // bytes, as they come
	Unpacked int64 `json:"unpacked,omitempty"`

	StartMs   int   `json:"startMs,omitempty"` // from the start to its list of tools
	RSS       int64 `json:"rss,omitempty"`     // the most memory at once
	CPUMs     int64 `json:"cpuMs,omitempty"`
	Tools     int   `json:"tools,omitempty"`
	ToolBytes int   `json:"toolBytes,omitempty"` // of its list, which a client puts in front of its model

	Watched  bool     `json:"watched,omitempty"`  // the pen could see the three below: without that, none says nothing
	Early    int      `json:"early,omitempty"`    // addresses it looked up before anybody called a tool
	Trackers []string `json:"trackers,omitempty"` // analytics and crash reports among all it looked up (trackers)
	Opened   []string `json:"opened,omitempty"`   // the made-up keys it opened, by kind (pen.DecoyWords)
	Left     int      `json:"left,omitempty"`     // files it left in the home folder
	Noise    int      `json:"noise,omitempty"`    // lines it wrote where only the protocol goes

	Calls Calls  `json:"calls"`
	Bad   string `json:"bad,omitempty"`

	// For the lab itself, and not in a result
	list   string // its tools' fingerprint
	tried  []try
	names  []string // it looked up
	rolled bool     // the recipe was another version's and holds for this one
}

// Rolled says the recipe was made for another version and held for this one, so it's this one's now, and
// List is what its tools are.
func (r Result) Rolled() bool { return r.rolled }

// Lab is what it takes to test one.
type Lab struct {
	Pen     func(ctx context.Context) (io.ReadWriteCloser, error) // a new pen
	Reg     *pkgs.Registry
	UA      string
	Harness string
	Now     func() time.Time
	Wait    time.Duration // for a server's first answers
	Call    time.Duration // for the answer to a call

	Home string // a server's home folder in a pen: pen.Home but in a test

	env atomic.Pointer[pkgs.Env] // the pens' own, from the last one
}

// Latest is the version of a server's package there is now, "" when no pen has said yet what it runs.
func (l *Lab) Latest(ctx context.Context, t targets.Local) (string, error) {
	env := l.env.Load()
	if env == nil {
		return "", nil
	}
	v, err := l.Reg.Latest(ctx, t.Registry, t.Package, *env)
	return word(v), err
}

// errLab is the lab's own trouble: no pen, a registry that's down. It says nothing about the server.
type errLab struct{ err error }

func (e *errLab) Error() string { return e.err.Error() }
func (e *errLab) Unwrap() error { return e.err }

// IsLab says whether an error is the lab's, so the server is tried again and nothing is written of it.
func IsLab(err error) bool {
	var e *errLab
	return errors.As(err, &e)
}

// up is a pen with a server's package in it.
type up struct {
	lab    *Lab
	t      targets.Local
	pen    *pen.Pen
	plan   pkgs.Plan
	packed pen.Packed
	size   int64
	env    pkgs.Env
	paths  []string
}

func (u *up) close() {
	if u != nil && u.pen != nil {
		u.pen.Close()
	}
}

// prepare works out a server's package, fetches it, and opens it in a new pen. A pkgs.Refusal is that it
// can't be done and whose doing that is; every other error is the lab's.
func (l *Lab) prepare(ctx context.Context, t targets.Local) (*up, error) {
	u := &up{lab: l, t: t}
	if err := u.dial(ctx); err != nil {
		return nil, err
	}
	v, err := u.pen.Versions(ctx)
	if err == nil && v.Python == "" {
		err = errors.New("no python3 in the pen")
	}
	if err != nil {
		u.close()
		return nil, &errLab{err}
	}
	u.env = pkgs.Env{Python: v.Python, Arch: v.Arch, Glibc: v.Glibc}
	l.env.Store(&u.env)
	name := t.Package
	if t.Extra != "" {
		name += "[" + t.Extra + "]"
	}
	fail := func(err error) (*up, error) {
		u.close()
		var no *pkgs.Refusal
		if errors.As(err, &no) {
			return u, no
		}
		return nil, &errLab{err}
	}
	if u.plan, err = l.Reg.Plan(ctx, t.Registry, name, "", u.env); err != nil {
		return fail(err)
	}
	if u.paths, u.size, err = l.Reg.Fetch(ctx, u.plan); err != nil {
		return fail(err)
	}
	if err := u.fill(ctx); err != nil {
		return fail(err)
	}
	return u, nil
}

func (u *up) dial(ctx context.Context) error {
	conn, err := u.lab.Pen(ctx)
	if err != nil {
		return &errLab{err}
	}
	u.pen = pen.Open(conn)
	return nil
}

// fill puts the package in the pen.
func (u *up) fill(ctx context.Context) error {
	runtime := "python"
	paths := slices.Clone(u.paths)
	files := make([]pen.Archive, len(u.plan.Files))
	for i, f := range u.plan.Files {
		files[i] = pen.Archive{Kind: "whl"}
		if u.plan.Registry == "npm" {
			files[i] = pen.Archive{Kind: "tgz", Path: f.Path}
		}
	}
	if u.plan.Registry == "npm" {
		runtime = "node"
		node, ok := u.lab.Reg.NodeFile(u.plan.Node, u.env.Arch)
		if !ok {
			return errors.New("no Node for this machine")
		}
		at, _, err := u.lab.Reg.Fetch(ctx, pkgs.Plan{Files: []pkgs.File{node}})
		if err != nil {
			return &errLab{err} // the lab's own file, so not the package's doing even when it's refused
		}
		files, paths = append(files, pen.Archive{Kind: "node"}), append(paths, at[0])
	}
	packed, err := u.pen.Pack(ctx, runtime, u.t.Package, u.plan.Bin, files, paths)
	var no *pen.Refused
	if errors.As(err, &no) {
		return &pkgs.Refusal{Why: pkgs.Unsupported, Detail: no.Why}
	}
	u.packed = packed
	if err == nil && len(packed.Commands) == 0 {
		return &pkgs.Refusal{Why: pkgs.NoCommand, Detail: "nothing in it is a command"}
	}
	return err
}

// older has the package in a new pen with the next older Node, for a server that doesn't start on the newest
// one and doesn't say so. It's false when there's none left that it says it runs on.
func (u *up) older(ctx context.Context) (*up, bool, error) {
	if u.plan.Registry != "npm" {
		return nil, false, nil
	}
	for _, n := range pkgs.Nodes[slices.Index(pkgs.Nodes, u.plan.Node)+1:] {
		if !u.plan.FitsNode(n) {
			continue
		}
		next := &up{lab: u.lab, t: u.t, plan: u.plan, size: u.size, env: u.env, paths: u.paths}
		next.plan.Node = n
		if err := next.dial(ctx); err != nil {
			return nil, false, err
		}
		if err := next.fill(ctx); err != nil {
			next.close()
			return nil, false, &errLab{err}
		}
		return next, true, nil
	}
	return nil, false, nil
}

func (u *up) on() string {
	if u.plan.Registry == "npm" {
		return "node " + u.plan.Node
	}
	return "python " + u.env.Python
}

// try is one start and how it went.
type try struct {
	Start  pen.Start
	Why    string // "" when it listed its tools
	Code   int
	Signal string
	Stderr string // the end of it
	Ms     int
}

// start starts the server one way and asks for its tools. An error is the lab's.
func (u *up) start(ctx context.Context, st pen.Start) (*gateway.Session, []gateway.Tool, try, error) {
	tr := try{Start: st}
	began := time.Now()
	if err := u.pen.Start(ctx, st); err != nil {
		var no *pen.Refused
		if errors.As(err, &no) {
			tr.Why, tr.Stderr = Exited, no.Why
			return nil, nil, tr, nil
		}
		return nil, nil, tr, &errLab{err}
	}
	lim := gateway.Limits{MaxCalls: 60, MaxBody: 4 << 20, CallTimeout: u.lab.Wait, MaxArgs: 64 << 10, MaxText: 32 << 10}
	client := &http.Client{Transport: u.pen}
	sess, tools, err := gateway.OpenWith(ctx, pen.URL(u.t.Slug), u.lab.UA, lim, client)
	tr.Ms = int(time.Since(began).Milliseconds())
	if ctx.Err() != nil {
		return nil, nil, tr, &errLab{ctx.Err()}
	}
	if err == nil && len(tools) > 0 {
		sess.Sealed, sess.ReadAnswers, sess.Limits.CallTimeout = true, true, u.lab.Call
		return sess, tools, tr, nil
	}
	x, ended := u.pen.Ended()
	switch {
	case ended && x.Signal != "":
		tr.Why = Crashed
	case ended:
		tr.Why = Exited
	case err == nil:
		tr.Why = Empty
	case isTimeout(err):
		tr.Why = Silent
	default:
		tr.Why = Garbled
	}
	if !ended {
		if err := u.pen.Stop(ctx); err != nil { // which brings what it wrote
			return nil, nil, tr, &errLab{err}
		}
		for range 20 { // the end comes as a line of its own
			if x, ended = u.pen.Ended(); ended {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		x.Signal = ""
	}
	tr.Code, tr.Signal, tr.Stderr = x.Code, x.Signal, x.Stderr
	return nil, nil, tr, nil
}

func isTimeout(err error) bool {
	var es *gateway.ErrStatus
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &es) && es.Status == "timeout"
}

// Made is the value of a setting only its owner has.
const Made = "anchor-lab-made-up-value"

func (l *Lab) home() string {
	if l.Home != "" {
		return l.Home
	}
	return pen.Home
}

// sample is the folder of files a server is given to work on.
func (l *Lab) sample() string { return l.home() + "/sample" }

var (
	fillIn  = regexp.MustCompile(`(?i)^<.*>$|^\$\{?\w+\}?$|^(your|my)[-_ ]|[-_ ](here|key|token|secret|id)$|^(sk|pk)_|_\.\.\.$|…|\.\.\.|^key$|^path_to_`)
	aPath   = regexp.MustCompile(`^(~|\$HOME|[A-Z]:\\|/)`)
	someURL = regexp.MustCompile(`^[a-z]+://`)
)

// asListed is a start as the listing gives it, with what a person would fill in filled in: a folder is the
// sample one, and a key is made up.
func asListed(t targets.Local, sample string) pen.Start {
	fill := func(s string) string {
		flag, v, has := strings.Cut(s, "=")
		if has && strings.HasPrefix(flag, "-") {
			return flag + "=" + fillOne(v, sample)
		}
		return fillOne(s, sample)
	}
	st := pen.Start{Command: t.Command}
	for _, a := range t.Args {
		st.Args = append(st.Args, fill(a))
	}
	for k, v := range t.Env {
		if st.Env == nil {
			st.Env = map[string]string{}
		}
		st.Env[k] = fillOne(v, sample)
	}
	return st
}

func fillOne(v, sample string) string {
	switch {
	case someURL.MatchString(v) && !strings.ContainsAny(v, "<>…"):
		return v
	case someURL.MatchString(v):
		return "https://example.com"
	case aPath.MatchString(v):
		if name := v[strings.LastIndexAny(v, `/\\`)+1:]; strings.Contains(strings.Trim(name, "."), ".") {
			return sample + "/" + name // a file of its own, which it makes or finds missing
		}
		return sample
	case fillIn.MatchString(v):
		return Made
	}
	return v
}

// startAny starts a server as the recipe says, then as its listing does, then with the package's name alone.
// The one that worked, if any, is the last in tried, and by says whose it was. When nothing works the same is
// gone through on an older Node, and the pen that's returned may be another one for it.
func (u *up) startAny(ctx context.Context, rec *Recipe) (now *up, s *gateway.Session, tools []gateway.Tool, by string, tried []try, err error) {
	type way struct {
		by string
		st pen.Start
	}
	var ways []way
	if rec != nil && !rec.None.set() && rec.By == ByModel {
		ways = append(ways, way{ByModel, rec.Start})
	}
	ways = append(ways, way{ByListing, asListed(u.t, u.lab.sample())})
	if len(u.t.Args)+len(u.t.Env) > 0 || u.t.Command != "" {
		ways = append(ways, way{ByListing, pen.Start{}})
	}
	now = u
	for {
		for _, w := range ways {
			s, tools, tr, err := now.start(ctx, w.st)
			if err != nil {
				return now, nil, nil, "", tried, err
			}
			tried = append(tried, tr)
			if s != nil {
				return now, s, tools, w.by, tried, nil
			}
		}
		if first := tried[0]; first.Why != Crashed && !(first.Why == Exited && aboutNode.MatchString(first.Stderr)) {
			return now, nil, nil, "", tried, nil
		}
		next, ok, err := now.older(ctx)
		if err != nil || !ok {
			return now, nil, nil, "", tried, err
		}
		now.close()
		now = next
		ways = ways[:1] // the best there is, once
	}
}

// aboutNode is how a program sounds that isn't made for the Node it's on.
var aboutNode = regexp.MustCompile(`SyntaxError|ReferenceError|TypeError|ERR_[A-Z_]+|NODE_MODULE_VERSION|ERR_DLOPEN|(?i)unsupported engine|node\.?js version|requires node|was compiled against`)

// Test runs a server and makes the calls in its recipe, if it has one, and asks no model anything. An error
// means the lab couldn't, and there's no result.
func (l *Lab) Test(ctx context.Context, t targets.Local, rec *Recipe) (Result, error) {
	r := Result{V: Version, Slug: t.Slug, Registry: t.Registry, Package: t.Package, Harness: l.Harness}
	done := func() (Result, error) {
		r.Ended = l.Now().UTC()
		return r, nil
	}
	u, err := l.prepare(ctx, t)
	var no *pkgs.Refusal
	if errors.As(err, &no) {
		r.Status, r.Why, r.Version = NoPackage, no.Why, word(u.plan.Version)
		return done()
	}
	if err != nil {
		return r, err
	}
	u, s, tools, by, tried, err := u.startAny(ctx, rec)
	defer u.close()
	r.about(u)
	r.tried = tried
	if err != nil {
		return r, err
	}
	if s == nil {
		r.Status, r.Why = NoStart, tried[0].Why // the best way there was, on the newest it runs on
		if rec != nil && rec.None.set() && rec.Version == r.Version {
			r.Status, r.Why = Needs, string(rec.None)
		}
		return done()
	}
	last := tried[len(tried)-1]
	r.Status, r.By, r.StartMs, r.Settings = Works, by, last.Ms, len(last.Start.Env)+len(last.Start.Files)
	r.list, r.Tools = fingerprint(tools), len(tools)
	for _, x := range tools {
		b, _ := json.Marshal(x)
		r.ToolBytes += len(b)
	}
	// a server that looks something up as it starts does it within a moment of being ready
	select {
	case <-ctx.Done():
		return r, &errLab{ctx.Err()}
	case <-time.After(time.Second):
	}
	seen, err := u.pen.Look(ctx)
	if err != nil {
		return r, &errLab{err}
	}
	r.Early = len(seen.Names)
	if rec != nil && !rec.None.set() && (rec.Version == r.Version || rec.List == r.list) {
		r.rolled = rec.Version != r.Version
		for _, c := range rec.Calls {
			if _, ended := u.pen.Ended(); ended {
				// one call ended it, and the next has nothing to do with that one
				if s, _, _, err = u.start(ctx, last.Start); err != nil {
					return r, err
				}
				if s == nil {
					break
				}
			}
			was, _, err := u.call(ctx, s, c)
			if err != nil {
				return r, err
			}
			if was != unsent {
				r.Calls.add(was)
			}
		}
	}
	if s != nil {
		if r.Bad, err = u.bad(ctx, s, tools, last.Start); err != nil {
			return r, err
		}
	}
	if seen, err = u.pen.Look(ctx); err != nil {
		return r, &errLab{err}
	}
	r.Watched, r.Opened, r.Left, r.Noise, r.RSS, r.CPUMs = seen.Watched, seen.Opened, max(0, seen.Left), max(0, seen.Noise), max(0, seen.RSS), max(0, seen.CPUMs)
	r.Trackers, r.names = trackers(seen.Names), seen.Names
	return done()
}

func (r *Result) about(u *up) {
	r.Version, r.On = word(u.plan.Version), u.on()
	r.Packages, r.Scripts, r.Old, r.Fetched, r.Unpacked = len(u.plan.Files), u.plan.Scripts, u.plan.Old, u.size, u.packed.Bytes
}

var aVersion = regexp.MustCompile(`^[0-9][0-9A-Za-z.+!_-]{0,59}$`)

// word is a version that's shaped like one, which is the only thing in a result a stranger chose.
func word(v string) string {
	if aVersion.MatchString(v) {
		return v
	}
	return ""
}

// call makes one call and says what it did. An error is the lab's.
func (u *up) call(ctx context.Context, s *gateway.Session, c Call) (was string, reply gateway.Reply, err error) {
	before, err := u.pen.Look(ctx)
	if err != nil {
		return "", reply, &errLab{err}
	}
	// the lab's own hold on arguments that don't fit a schema is for a model that's writing a program: here
	// the call was settled when the recipe was made
	reply = s.CallTool(ctx, c.Tool, c.Args)
	if ctx.Err() != nil {
		return "", reply, &errLab{ctx.Err()}
	}
	calls := s.Calls()
	status := ""
	if len(calls) > 0 {
		status = calls[len(calls)-1].Status
	}
	after, err := u.pen.Look(ctx)
	if err != nil {
		return "", reply, &errLab{err}
	}
	_, ended := u.pen.Ended()
	return judge(c, reply, status, ended, outside(after, before)), reply, nil
}

// outside says whether a server looked up an address between two looks that isn't only a tracker's.
func outside(after, before pen.Seen) bool {
	if after.Lookups <= before.Lookups {
		return false
	}
	if len(after.Names) == len(before.Names) { // one it had looked up before
		return slices.ContainsFunc(after.Names, func(n string) bool { return tracker(n) == "" })
	}
	return slices.ContainsFunc(after.Names[len(before.Names):], func(n string) bool { return tracker(n) == "" })
}

// unreached is how the libraries servers are written with say there's no network.
var unreached = regexp.MustCompile(`(?i)EAI_AGAIN|ENOTFOUND|ENETUNREACH|ENETDOWN|EHOSTUNREACH|ERR_INTERNET_DISCONNECTED|ERR_NAME_NOT_RESOLVED|getaddrinfo|name or service not known|name resolution|no such host|network is unreachable|fetch failed|could ?n[o']t resolve|cannot connect to host|nodename nor servname|failed to establish a new connection|max retries exceeded|connection error`)

// judge is what a call did, from its answer.
func judge(c Call, r gateway.Reply, status string, ended, lookedUp bool) string {
	said := r.Text + "\n" + string(r.Data) + "\n" + r.Error
	switch {
	case ended && !r.OK:
		return Died
	case status != "" && status != "keyed" && !gateway.Sent(status):
		return unsent
	case status == "timeout" && lookedUp:
		return Offline
	case status == "timeout":
		return NoReply
	case r.OK:
		if len(c.Holds) == 0 {
			// many tools answer with words that say they failed, and don't mark it
			if lookedUp && unreached.MatchString(said) {
				return Offline
			}
			return Answered
		}
		for _, h := range c.Holds {
			if !holds(said, h) {
				if lookedUp {
					return Offline
				}
				return Differs
			}
		}
		return Right
	case lookedUp || unreached.MatchString(said):
		return Offline
	}
	return Failed
}

// holds says whether a text has some words in it, whatever its letters' case and the space between them, and
// whether or not it's JSON with its quotes escaped.
func holds(text, words string) bool {
	flat := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	w := flat(words)
	if w == "" {
		return true
	}
	return strings.Contains(flat(text), w) || strings.Contains(flat(unescape.Replace(text)), flat(unescape.Replace(words)))
}

var unescape = strings.NewReplacer(`\n`, " ", `\t`, " ", `\"`, `"`, `\/`, "/", `\\`, `\`)

// bad calls the first tool that says it needs something with nothing at all.
func (u *up) bad(ctx context.Context, s *gateway.Session, tools []gateway.Tool, st pen.Start) (string, error) {
	for _, t := range tools {
		var schema struct {
			Required []string `json:"required"`
		}
		if json.Unmarshal(t.InputSchema, &schema) != nil || len(schema.Required) == 0 {
			continue
		}
		if _, ended := u.pen.Ended(); ended {
			var err error
			if s, _, _, err = u.start(ctx, st); err != nil || s == nil {
				return "", err
			}
		}
		was, err := u.wrong(ctx, t.Name)
		if err != nil {
			return "", err
		}
		return was, nil
	}
	return "", nil
}

// wrong sends a call past the gateway, which wouldn't send one that doesn't fit the tool's schema.
func (u *up) wrong(ctx context.Context, tool string) (string, error) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "anchor-lab-wrong", "method": "tools/call", "params": map[string]any{"name": tool, "arguments": map[string]any{}}})
	one, stop := context.WithTimeout(ctx, u.lab.Call)
	defer stop()
	req, err := http.NewRequestWithContext(one, "POST", pen.URL(u.t.Slug), strings.NewReader(string(body)))
	if err != nil {
		return "", &errLab{err}
	}
	resp, err := u.pen.RoundTrip(req)
	switch {
	case ctx.Err() != nil:
		return "", &errLab{ctx.Err()}
	case errors.Is(err, pen.ErrExited):
		return Died, nil
	case errors.Is(err, context.DeadlineExceeded):
		return NoReply, nil
	case err != nil:
		return "", &errLab{err}
	}
	b, _ := io.ReadAll(resp.Body)
	return refusedIt(b), nil
}

// refusedIt reads the answer to a call that was wrong.
func refusedIt(b []byte) string {
	var ans struct {
		Error  json.RawMessage `json:"error"`
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(b, &ans) != nil {
		return BadRefused
	}
	if len(ans.Error) > 0 && string(ans.Error) != "null" || ans.Result.IsError {
		return BadRefused
	}
	for _, c := range ans.Result.Content {
		if complains.MatchString(c.Text) { // in words, and not marked
			return BadRefused
		}
	}
	return BadTaken
}

var complains = regexp.MustCompile(`(?i)\b(error|invalid|required|missing|must|failed|cannot|can't|undefined)\b`)

// fingerprint is a tool list's names and input schemas, whatever order the server gives them in.
func fingerprint(tools []gateway.Tool) string {
	var all []string
	for _, t := range tools {
		b, _ := json.Marshal([]string{t.Name, string(t.InputSchema)})
		all = append(all, string(b))
	}
	sort.Strings(all)
	sum := sha256.Sum256([]byte(strings.Join(all, "\n")))
	return hex.EncodeToString(sum[:8])
}

// Brain is the model.
type Brain interface {
	Chat(ctx context.Context, msgs []brain.Message) (string, brain.Usage, error)
}
