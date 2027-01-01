package targets

import "testing"

// A listing's page is written from what a vendor says, so how to start a server is a stranger's line. What's
// read of it is never more than a package's command, its arguments and its settings, in their shapes.
func FuzzHowAListingStartsIt(f *testing.F) {
	f.Add("claude mcp add a -e K=v -- npx -y @a/b@latest --stdio", `{"mcpServers":{"a":{"command":"uvx","args":["--from","x[y]","z"],"env":{"A":1}}}}`, "@a/b")
	f.Add(`FOO="a\"b" npx -p x 'y z' && rm -rf / # no`, `{"servers":null}`, "x")
	f.Fuzz(func(t *testing.T, line, config, name string) {
		l, ok := localOf([]pkg{{"npm", name}, {"pypi", name}}, connect{Install: line, ClaudeCode: line, Config: []byte(config)})
		if !ok || l.Package != name {
			t.Fatalf("%+v", l)
		}
		if l.Command == "" && len(l.Args)+len(l.Env) == 0 {
			return
		}
		l.Slug, l.Name = "x", "x"
		if err := CheckLocal(l); err != nil {
			t.Fatalf("%+v: %v", l, err)
		}
	})
}
