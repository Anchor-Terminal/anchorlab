package targets

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// Local is an MCP server that runs on its user's own machine: a package from npm or PyPI, and how its
// listing says to start it. The lab runs it in a pen (package pen).
type Local struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Company  string `json:"company,omitempty"`
	Registry string `json:"registry"` // npm | pypi
	Package  string `json:"package"`
	Extra    string `json:"extra,omitempty"` // PyPI's word for an optional part of it: mcp in graphify[mcp]
	// Command is which of the package's commands the listing starts, empty for the one npx or uvx would.
	// Args and Env go with it. What a person is meant to fill in is still the listing's own example.
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

var (
	npmName  = regexp.MustCompile(`^(@[a-z0-9~_-][a-z0-9._~-]*/)?[A-Za-z0-9~_-][A-Za-z0-9._~-]*$`)
	pypiName = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	command  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$`)
	extras   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._,-]{0,99}$`)
	setting  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)
)

// CheckLocal says what's wrong with one, nil for nothing.
func CheckLocal(l Local) error {
	switch {
	case !slugOK.MatchString(l.Slug):
		return errors.New("not a slug")
	case len(l.Name) == 0 || len(l.Name) > 120:
		return errors.New("no name, or one over 120 characters")
	case l.Company != "" && !companyOK.MatchString(l.Company):
		return errors.New("not a company id")
	case l.Registry != "npm" && l.Registry != "pypi":
		return errors.New("a registry the lab doesn't read")
	case len(l.Package) > 214 || l.Registry == "npm" && !npmName.MatchString(l.Package) || l.Registry == "pypi" && !pypiName.MatchString(l.Package):
		return errors.New("not a package's name")
	case l.Extra != "" && (l.Registry != "pypi" || !extras.MatchString(l.Extra)):
		return errors.New("not an extra")
	case l.Command != "" && !command.MatchString(l.Command):
		return errors.New("not a command's name")
	case len(l.Args) > 40 || len(l.Env) > 40:
		return errors.New("over 40 arguments or settings")
	}
	for _, a := range l.Args {
		if len(a) > 500 || strings.ContainsRune(a, 0) {
			return errors.New("an argument over 500 characters")
		}
	}
	for k, v := range l.Env {
		if !setting.MatchString(k) || len(v) > 500 || strings.ContainsRune(v, 0) {
			return errors.New("not a setting")
		}
	}
	return nil
}

type pkg struct {
	Registry string `json:"registry"`
	Name     string `json:"name"`
}

// connect is what a listing says to run, each of them a line to copy or a client's config to paste.
type connect struct {
	Install    string          `json:"install"`
	ClaudeCode string          `json:"claudeCode"`
	Config     json.RawMessage `json:"config"`
}

// localOf is the server a listing names a package for, with how it's started: from the config when it has
// one, which is exact, then from a command, and with nothing but the package's name when neither starts it.
func localOf(packages []pkg, how connect) (l Local, ok bool) {
	can := slices.DeleteFunc(slices.Clone(packages), func(p pkg) bool { return p.Registry != "npm" && p.Registry != "pypi" })
	if len(can) == 0 {
		return l, false
	}
	l = Local{Registry: can[0].Registry, Package: can[0].Name}
	all := starts(how)
search:
	for _, s := range all {
		for _, p := range can {
			if got, ok := s.of(p); ok {
				l = got
				break search
			}
		}
	}
	if l.Registry == "pypi" {
		for _, s := range all { // a line that only installs it says so too
			for _, w := range s.words {
				if m := version.FindStringSubmatch(w); m != nil && len(m[2]) > 2 && same(pkg{l.Registry, l.Package}, w) {
					l.Extra = strings.ReplaceAll(strings.Trim(m[2], "[]"), " ", "")
				}
			}
		}
		if !extras.MatchString(l.Extra) {
			l.Extra = ""
		}
	}
	return l, true
}

// start is one way a listing starts a server: the words of the command, and its settings.
type start struct {
	words []string
	env   map[string]string
}

func starts(how connect) (out []start) {
	var config struct {
		Servers map[string]server `json:"mcpServers"`
		VSCode  map[string]server `json:"servers"`
	}
	json.Unmarshal(how.Config, &config)
	for _, all := range []map[string]server{config.Servers, config.VSCode} {
		names := make([]string, 0, len(all))
		for n := range all {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			if s := all[n]; s.Command != "" {
				env := map[string]string{}
				for k, raw := range s.Env {
					var v string
					if json.Unmarshal(raw, &v) != nil {
						v = strings.Trim(string(raw), `"`)
					}
					env[k] = v
				}
				out = append(out, start{append([]string{s.Command}, s.Args...), env})
			}
		}
	}
	for _, line := range []string{how.ClaudeCode, how.Install} {
		for _, one := range commands(line) {
			out = append(out, one)
		}
	}
	return out
}

type server struct {
	Command string                     `json:"command"`
	Args    []string                   `json:"args"`
	Env     map[string]json.RawMessage `json:"env"`
}

// commands are the commands in a line to copy, each with the settings `claude mcp add` was given for it.
func commands(line string) (out []start) {
	for _, words := range words(line) {
		env := map[string]string{}
		for len(words) > 0 { // KEY=value in front of a command
			k, v, ok := strings.Cut(words[0], "=")
			if !ok || !setting.MatchString(k) {
				break
			}
			env[k], words = v, words[1:]
		}
		if len(words) > 3 && words[0] == "claude" && words[1] == "mcp" && words[2] == "add" {
			cut := slices.Index(words, "--")
			if cut < 0 {
				continue
			}
			for i := 3; i+1 < cut; i++ {
				if words[i] == "-e" || words[i] == "--env" {
					if k, v, ok := strings.Cut(words[i+1], "="); ok {
						env[k] = v
					}
				}
			}
			words = words[cut+1:]
		}
		if len(words) > 0 {
			out = append(out, start{words, env})
		}
	}
	return out
}

// words splits a line as a shell would, into the commands in it: on spaces outside quotes, and on the
// marks that end a command. A $ or a ` is left as it is, since nothing here runs in a shell.
func words(line string) (out [][]string) {
	var cmd []string
	var w strings.Builder
	in, quote := false, rune(0)
	word := func() {
		if in {
			cmd = append(cmd, w.String())
			w.Reset()
			in = false
		}
	}
	end := func() {
		word()
		if len(cmd) > 0 {
			out = append(out, cmd)
			cmd = nil
		}
	}
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		switch c := runes[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == '\\' && quote == '"' && i+1 < len(runes) && strings.ContainsRune("\"\\$`", runes[i+1]) {
				i++
				w.WriteRune(runes[i])
			} else {
				w.WriteRune(c)
			}
		case c == '\'' || c == '"':
			quote, in = c, true
		case c == '\\' && i+1 < len(runes):
			if i++; runes[i] != '\n' {
				w.WriteRune(runes[i])
				in = true
			}
		case c == '\n' || c == ';' || c == '|' || c == '&':
			end()
		case c == ' ' || c == '\t' || c == '\r':
			word()
		case c == '#' && !in:
			for i+1 < len(runes) && runes[i+1] != '\n' {
				i++
			}
		default:
			w.WriteRune(c)
			in = true
		}
	}
	end()
	return out
}

// runners are the commands that fetch a package and start it, by registry, and the flags of theirs that take
// a word after them.
var runners = []struct {
	words    []string
	registry string
}{
	{[]string{"npx"}, "npm"}, {[]string{"bunx"}, "npm"}, {[]string{"pnpx"}, "npm"}, {[]string{"npm", "exec"}, "npm"},
	{[]string{"pnpm", "dlx"}, "npm"}, {[]string{"yarn", "dlx"}, "npm"}, {[]string{"bun", "x"}, "npm"},
	{[]string{"uvx"}, "pypi"}, {[]string{"uv", "tool", "run"}, "pypi"}, {[]string{"pipx", "run"}, "pypi"},
}

// of is the start as one of a package's own commands, when that's what it starts.
func (s start) of(p pkg) (Local, bool) {
	l := Local{Registry: p.Registry, Package: p.Name, Env: s.env}
	done := func(args []string) (Local, bool) {
		l.Args = append([]string(nil), args...)
		if len(l.Env) == 0 {
			l.Env = nil
		}
		l.Slug, l.Name = "x", "x"
		err := CheckLocal(l)
		l.Slug, l.Name = "", ""
		// a step of setting it up, and not the server
		return l, err == nil && (len(args) == 0 || !slices.Contains(setup, args[0]))
	}
	w := s.words
	if len(w) > 2 && strings.EqualFold(w[0], "cmd") && strings.EqualFold(w[1], "/c") { // as it's started on Windows
		w = w[2:]
	}
	for _, r := range runners {
		if len(w) <= len(r.words) || !slices.Equal(w[:len(r.words)], r.words) {
			continue
		}
		if r.registry != p.Registry {
			return l, false
		}
		named, from := false, false
		for i := len(r.words); i < len(w); i++ {
			flag, v, has := strings.Cut(w[i], "=")
			switch {
			case flag == "--from" || flag == "--spec" || flag == "--package" || flag == "-p" && p.Registry == "npm":
				if !has {
					if i++; i < len(w) {
						v = w[i]
					}
				}
				from, named = true, named || same(p, v)
			case flag == "--with" || flag == "--env-file" || flag == "--with-requirements" || flag == "--python" || flag == "-p" || flag == "--index-url" || flag == "--extra-index-url":
				if !has {
					i++
				}
			case strings.HasPrefix(flag, "-"):
			case from && named:
				l.Command = w[i]
				return done(w[i+1:])
			case same(p, w[i]):
				return done(w[i+1:])
			default:
				return l, false
			}
		}
		return l, false
	}
	// a command the package has put on the machine, as `npm i -g` and `pip install` do: nothing says it's
	// this package's but the name
	if len(w) > 0 && command.MatchString(w[0]) && !slices.Contains(shells, w[0]) && akin(p.Name, w[0]) {
		l.Command = w[0]
		return done(w[1:])
	}
	return l, false
}

var setup = []string{"install", "configure", "init", "setup", "login", "auth", "quickstart", "help", "--help", "--version"}

// shells start a line that says how to install something, or runs something that isn't a package's command.
var shells = []string{"npm", "pnpm", "yarn", "bun", "pip", "pip3", "pipx", "uv", "node", "python", "python3", "docker", "git", "cd", "brew", "curl", "claude", "export", "cargo", "go", "sudo"}

var version = regexp.MustCompile(`^(.+?)(\[[^\]]*\])?([@=<>~!].*)?$`)

// same says whether a word such as @scope/name@latest or name[extra]==1.2 is a package.
func same(p pkg, word string) bool {
	scope := ""
	if strings.HasPrefix(word, "@") {
		scope, word = "@", word[1:]
	}
	m := version.FindStringSubmatch(word)
	if m == nil {
		return false
	}
	if p.Registry == "npm" {
		return scope+m[1] == p.Name
	}
	return plainName(m[1]) == plainName(p.Name)
}

var seps = regexp.MustCompile(`[-_.]+`)

func plainName(s string) string { return strings.ToLower(seps.ReplaceAllString(s, "-")) }

// akin says whether a command may be a package's: they share a word that isn't on every server.
func akin(name, command string) bool {
	every := []string{"mcp", "server", "cli", "the", "ai", "py", "js"}
	parts := strings.Split(plainName(strings.NewReplacer("@", "", "/", "-").Replace(name)), "-")
	low := strings.ToLower(command)
	for _, p := range parts {
		if len(p) > 1 && !slices.Contains(every, p) && strings.Contains(low, strings.TrimSuffix(strings.TrimSuffix(p, "mcp"), "shell")) {
			return true
		}
	}
	return false
}
