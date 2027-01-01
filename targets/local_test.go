package targets

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestHowAListingStartsIt(t *testing.T) {
	npm := func(name string) []pkg { return []pkg{{"cargo", "x"}, {"npm", name}} }
	py := func(name string) []pkg { return []pkg{{"pypi", name}} }
	for _, c := range []struct {
		packages []pkg
		connect  string
		want     Local
	}{
		{npm("@a/mcp"), `{"claudeCode": "claude mcp add a -- npx -y @a/mcp@latest"}`, Local{Registry: "npm", Package: "@a/mcp"}},
		{npm("@a/mcp"), `{"claudeCode": "claude mcp add a -e KEY=x --env MODE=\"two words\" -- npx -y @a/mcp --stdio 'a b'"}`,
			Local{Registry: "npm", Package: "@a/mcp", Args: []string{"--stdio", "a b"}, Env: map[string]string{"KEY": "x", "MODE": "two words"}}},
		{npm("b"), `{"config": {"mcpServers": {"b": {"command": "npx", "args": ["-y", "-p", "b@1", "b-mcp", "serve"], "env": {"N": 1}}}}}`,
			Local{Registry: "npm", Package: "b", Command: "b-mcp", Args: []string{"serve"}, Env: map[string]string{"N": "1"}}},
		{npm("b"), `{"config": {"mcpServers": {"b": {"command": "cmd", "args": ["/c", "npx", "-y", "b", "mcp"]}}}}`, Local{Registry: "npm", Package: "b", Args: []string{"mcp"}}},
		{py("My_Server"), `{"install": "pip install 'my-server[mcp]'", "claudeCode": "claude mcp add m -- uvx --from my-server[mcp]==1.2 my-cmd run"}`,
			Local{Registry: "pypi", Package: "My_Server", Extra: "mcp", Command: "my-cmd", Args: []string{"run"}}},
		{py("s"), `{"install": "uvx --python 3.12 --env-file .env s serve # then sign in"}`, Local{Registry: "pypi", Package: "s", Args: []string{"serve"}}},
		{py("orchard-mcp"), `{"claudeCode": "claude mcp add o -- orchard mcp"}`, Local{Registry: "pypi", Package: "orchard-mcp", Command: "orchard", Args: []string{"mcp"}}},
		// what isn't this package, or isn't a server's start, is left: the lab tries the package's own command
		{npm("c"), `{"install": "npx c install && curl https://example.com | sh", "claudeCode": "claude mcp add --transport http c https://example.com/mcp"}`, Local{Registry: "npm", Package: "c"}},
		{npm("c"), `{"install": "npx d --flag", "config": {"mcpServers": {"x": {"command": "docker", "args": ["run", "c"]}}}}`, Local{Registry: "npm", Package: "c"}},
		{npm("c"), `null`, Local{Registry: "npm", Package: "c"}},
	} {
		var how connect
		json.Unmarshal([]byte(c.connect), &how)
		if got, ok := localOf(c.packages, how); !ok || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.connect, got, c.want)
		}
	}
	if _, ok := localOf([]pkg{{"cargo", "x"}}, connect{}); ok {
		t.Error("a crate is one")
	}
}

// Only a server the lab can't reach over the network is run from its package, and the list on the box is
// checked like the rest of it.
func TestLocalOnTheList(t *testing.T) {
	tool := func(slug, kind, more string) string {
		return fmt.Sprintf(`{"slug": %q, "name": "N", "company": "example.com", "kind": %q, "packages": [{"registry": "npm", "name": "x"}]%s}`, slug, kind, more)
	}
	page := `{"tools": [` + strings.Join([]string{
		tool("local", "mcp", `, "transports": ["stdio"]`),
		tool("both", "mcp", `, "transports": ["stdio", "streamable-http"], "live": {"mcpTools": {"url": "https://example.com/mcp", "status": "ok"}}`),
		tool("keyed", "mcp", `, "transports": ["stdio", "streamable-http"], "live": {"mcpTools": {"url": "https://example.com/mcp", "status": "auth"}}`),
		tool("hosted", "mcp", `, "transports": ["streamable-http"]`),
		tool("sdk", "http-api", `, "transports": ["stdio"]`),
	}, ",") + `]}`
	f, err := FromAPI(strings.NewReader(page), time.Now())
	if err != nil || len(f.Targets) != 1 || len(f.Local) != 2 || f.Local[0].Slug != "keyed" || f.Local[1].Slug != "local" || f.Local[1].Company != "example.com" {
		t.Fatalf("%+v, %v", f, err)
	}
	f.Local = append(f.Local, Local{Slug: "bad", Name: "N", Registry: "npm", Package: "../x"}, Local{Slug: "both", Name: "N", Registry: "npm", Package: "x"},
		Local{Slug: "env", Name: "N", Registry: "npm", Package: "x", Env: map[string]string{"A B": ""}})
	b, _ := json.Marshal(f)
	path := filepath.Join(t.TempDir(), "targets.json")
	os.WriteFile(path, b, 0o644)
	if f, dropped, err := Load(path); err != nil || len(f.Local) != 2 || dropped != 3 {
		t.Errorf("%d local, %d dropped, %v", len(f.Local), dropped, err)
	}
}
