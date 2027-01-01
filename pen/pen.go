// Package pen runs a server that's made to run on its user's own machine: a package from npm or PyPI,
// which is a stranger's program. It's the cell's bigger sibling (package cell). A cell runs a program
// the lab's model wrote; a pen runs one somebody published, with everything it brought, and expects
// less of it. So a pen is started by systemd for one server and is gone after it, with no network, a
// user made for the run, none of the machine's files but the system's programs, and limits on memory,
// processes and time (systemd/anchor-lab-pen@.service).
//
// What a pen has is made up. Its home folder holds sample files to work on, and decoys: keys of the kinds
// such folders hold, which open nothing and tell the pen when they're opened. Its name server knows no
// names, and notes which were asked for. Every start of the server gets all of it new.
//
// The two halves talk in lines of JSON on the connection systemd gave the pen, but for the archives,
// which follow the first line as they are:
//
//	harness → pen   {"op":"pack","body":{"runtime":"node","name":"some-mcp","files":[{"kind":"tgz","path":"node_modules/some-mcp","size":1234},...]}}, then the bytes
//	pen → harness   {"op":"packed","ok":true,"body":{"commands":["some-mcp"],"readme":"...","ms":900}}
//	harness → pen   {"op":"start","body":{"command":"some-mcp","args":["--stdio"],"env":{"SOME_KEY":"..."}}}
//	pen → harness   {"op":"started","ok":true}
//	harness → pen   {"op":"in","line":"{\"jsonrpc\":..."}
//	pen → harness   {"op":"out","line":"{\"jsonrpc\":..."}
//	harness → pen   {"op":"look"}, {"op":"stop"}
//	pen → harness   {"op":"seen","body":{"names":["api.example.com"],"opened":["ssh"]}}, {"op":"exit","body":{"code":1,"stderr":"..."}}
//
// Serve is the pen's half (`anchor-lab pen`). Dial is the harness's, and trusts nothing the other end
// says: the server could have taken the pen over, so every line is size-capped and checked.
package pen

import (
	"encoding/json"
)

// Home is a server's home folder in a pen.
const Home = "/tmp/pen/home"

const (
	maxLine     = 24 << 20 // one line of this protocol
	maxOut      = 8 << 20  // one line the server writes
	maxStderr   = 6 << 10  // of its error output, the end of it, kept for each start
	maxReadme   = 48 << 10
	maxFiles    = 250000
	maxUnpacked = 3 << 30 // the pen's memory limit is less, and ends it first
	maxArchives = 4000
	maxNames    = 200 // names looked up that are kept
)

// Archive is one file that's sent into a pen.
type Archive struct {
	Kind string `json:"kind"` // tgz: npm's, unpacked at Path. whl: a wheel. node: npm's package of Node itself
	Path string `json:"path,omitempty"`
	Size int64  `json:"size"`
}

// Start is how a server is started: which of the package's commands, with what.
type Start struct {
	Command string            `json:"command,omitempty"` // "" for the one a person would get from npx or uvx
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Files   map[string]string `json:"files,omitempty"` // written in its home folder first: a config it wants, say
}

// Packed is what a pen found in the package.
type Packed struct {
	Commands []string `json:"commands,omitempty"`
	Readme   string   `json:"readme,omitempty"`
	Files    int      `json:"files,omitempty"`
	Bytes    int64    `json:"bytes,omitempty"`
	Ms       int      `json:"ms,omitempty"`
}

// Seen is what the server did that nobody asked about, since it was started.
type Seen struct {
	Names   []string `json:"names,omitempty"`  // names it looked up, each once, in order
	Lookups int      `json:"lookups"`          // and how often it looked any up
	Watched bool     `json:"watched"`          // the pen could see them: without that, none means nothing
	Opened  []string `json:"opened,omitempty"` // decoys it opened (decoys), each once
	Left    int      `json:"left"`             // files it left in its home folder
	RSS     int64    `json:"rss"`              // the most memory it had at once, as sampled, children included
	CPUMs   int64    `json:"cpuMs"`
	Noise   int      `json:"noise"` // lines on its output that aren't the protocol
}

// Exit is how a server ended.
type Exit struct {
	Code   int    `json:"code"`
	Signal string `json:"signal,omitempty"`
	Stderr string `json:"stderr,omitempty"`
}

// Versions are the programs a pen finds on its machine.
type Versions struct {
	Python string `json:"python,omitempty"`
	Glibc  string `json:"glibc,omitempty"`
	Arch   string `json:"arch,omitempty"`
	Git    bool   `json:"git,omitempty"`
}

// wire is one line. What's particular to an op is its body: one of the types above.
type wire struct {
	Op    string          `json:"op"`
	OK    bool            `json:"ok,omitempty"`
	Error string          `json:"error,omitempty"`
	Line  string          `json:"line,omitempty"`
	Body  json.RawMessage `json:"body,omitempty"`
}

type packBody struct {
	Runtime string    `json:"runtime"` // node | python
	Name    string    `json:"name"`
	Bin     string    `json:"bin,omitempty"` // npm: what npx would start, under the root
	Files   []Archive `json:"files"`
}
