// Package targets is the list of servers the lab tests. `anchor-lab targets` makes it from Anchor
// Terminal's public API (/api/v1/tools.json): the listings whose hosted MCP server answered the
// site's own probe without a key. The lab takes nothing from the list but a slug, a name, a company
// and an address, and checks the address again before calling.
package targets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/Anchor-Terminal/anchorlab/gateway"
	"github.com/Anchor-Terminal/anchorlab/seal"
)

// Version names the file's format.
const Version = "anchor-lab-targets/1"

// Target is one hosted MCP server to test.
type Target struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
	URL  string `json:"url"`
	// Company is the company's id as the site has it (a domain, or vendor-<name>), for filing what
	// the lab finds under research/<model>/<company>/<tool>/. Optional: a list without it files
	// under "unknown".
	Company string `json:"company,omitempty"`
	// OpenAPI is the address of the listing's OpenAPI document, in JSON or YAML, when what the
	// lab tests is a plain HTTP API and not an MCP server. URL is then where the API's requests
	// go, and may be empty to take the document's own server address. Optional: a list without
	// it is all MCP servers, as every list was before.
	OpenAPI string `json:"openapi,omitempty"`
	// Index says the server is from the site's index and not a reviewed listing, so no score waits
	// on its tests and it's tested less often. Optional: a list without it tests every server as a
	// reviewed one.
	Index bool `json:"index,omitempty"`
}

// File is targets.json.
type File struct {
	V       string    `json:"v"`
	Made    time.Time `json:"made"`
	Targets []Target  `json:"targets"`
	// Local is the servers that run on their user's own machine. Optional: a list without it has none.
	Local []Local `json:"local,omitempty"`
}

var slugOK = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,79}$`)
var companyOK = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,99}$`)

// Check says what's wrong with a target, nil for nothing.
func Check(t Target) error {
	if !slugOK.MatchString(t.Slug) {
		return errors.New("not a slug")
	}
	if len(t.Name) == 0 || len(t.Name) > 120 {
		return errors.New("no name, or one over 120 characters")
	}
	if t.Company != "" && !companyOK.MatchString(t.Company) {
		return errors.New("not a company id")
	}
	if t.OpenAPI != "" {
		if err := gateway.CheckURL(t.OpenAPI); err != nil {
			return err
		}
		if t.URL == "" {
			return nil
		}
	}
	return gateway.CheckURL(t.URL)
}

// Load reads targets.json and keeps the targets that pass Check. dropped counts the rest.
func Load(path string) (f File, dropped int, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return f, 0, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, 0, err
	}
	if f.V != Version {
		return f, 0, fmt.Errorf("%s is %q, want %q", path, f.V, Version)
	}
	keep := f.Targets[:0]
	seen := map[string]bool{}
	for _, t := range f.Targets {
		if Check(t) != nil || seen[t.Slug] {
			dropped++
			continue
		}
		seen[t.Slug] = true
		keep = append(keep, t)
	}
	f.Targets = keep
	kept := f.Local[:0]
	for _, l := range f.Local {
		if CheckLocal(l) != nil || seen[l.Slug] {
			dropped++
			continue
		}
		seen[l.Slug] = true
		kept = append(kept, l)
	}
	f.Local = kept
	return f, dropped, nil
}

// API is where the list comes from by default: page 1 of the listings, which FromPages follows to
// the last.
const API = "https://www.anchorterminal.com/api/v1/tools.json"

// IndexAPI is where the index comes from by default: the MCP servers and APIs the site lists from
// public catalogues without reviewing them.
const IndexAPI = "https://www.anchorterminal.com/api/v1/indexed.json"

// FromAPI makes the list from Anchor Terminal's /api/v1/tools.json: every listing whose hosted MCP
// server the site's probe found answering and listing its tools without a key, and every plain HTTP
// API with an OpenAPI document that needs no key for at least some of it (auth none or mixed). The
// MCP servers need no account of ours, so the lab tests them with no credentials at all. An API
// marked mixed may answer most requests with a 401, which the result records as auth.
//
// The listings come in pages, and one page isn't the list: a body that names a page after it is
// refused, for FromPages to read instead.
func FromAPI(r io.Reader, now time.Time) (File, error) {
	return FromPages(r, now, nil, nil)
}

// maxPages is far more pages than the site has, so a wrong next can't go on for ever.
const maxPages = 2000

// errMoved is the site changing between two pages: each carries the version of the listings it was
// cut from.
var errMoved = errors.New("the site's listings changed while their pages were being read; run it again")

// FromPages is FromAPI for a list that comes in pages, reading each page after the first from the
// address the one before it names, with get.
//
// held is the listings the box has a sealed key for, each with the origin the key is sealed to. One
// that needs a key for everything is on the list because of it: its MCP server when that's where the
// key goes, and otherwise its API, when it has a description.
func FromPages(first io.Reader, now time.Time, get func(address string) ([]byte, error), held map[string]string) (File, error) {
	f, next, version, err := onePage(first, now, held)
	for n := 2; err == nil && next != ""; n++ {
		if get == nil {
			return f, fmt.Errorf("one page of the listings, with more at %s: give the address, not a saved page", next)
		}
		if n > maxPages {
			return f, fmt.Errorf("over %d pages", maxPages)
		}
		b, e := get(next)
		if e != nil {
			return f, fmt.Errorf("page %d: %w", n, e)
		}
		var p File
		var v string
		if p, next, v, err = onePage(bytes.NewReader(b), now, held); err != nil {
			return f, fmt.Errorf("page %d: %w", n, err)
		}
		if v != version {
			return f, errMoved
		}
		f.Targets, f.Local = append(f.Targets, p.Targets...), append(f.Local, p.Local...)
	}
	sort.Slice(f.Targets, func(i, j int) bool { return f.Targets[i].Slug < f.Targets[j].Slug })
	sort.Slice(f.Local, func(i, j int) bool { return f.Local[i].Slug < f.Local[j].Slug })
	return f, err
}

// onePage is the targets in one page of the listings, the address of the page after it and the
// version of the list it's from. A site from before the pages has every listing in the first.
func onePage(r io.Reader, now time.Time, held map[string]string) (File, string, string, error) {
	f := File{V: Version, Made: now.UTC()}
	var api struct {
		Next    string `json:"next"`
		Version string `json:"version"`
		Tools   []struct {
			Slug    string `json:"slug"`
			Name    string `json:"name"`
			Company string `json:"company"`
			Kind    string `json:"kind"`
			Auth    string `json:"auth"`
			OpenAPI string `json:"openapi"`
			// for a server that runs on its user's machine
			Transports []string        `json:"transports"`
			Packages   []pkg           `json:"packages"`
			Connect    json.RawMessage `json:"connect"`
			Live       struct {
				MCPTools *probe `json:"mcpTools"`
			} `json:"live"`
			MCPTools *probe `json:"mcpTools"`
		} `json:"tools"`
	}
	if err := json.NewDecoder(r).Decode(&api); err != nil {
		return f, "", "", fmt.Errorf("not the API's tools.json: %w", err)
	}
	if len(api.Tools) == 0 {
		return f, "", "", errors.New("the API listed no tools")
	}
	for _, l := range api.Tools {
		m := l.Live.MCPTools
		if m == nil {
			m = l.MCPTools
		}
		if m != nil && m.Status == "ok" && !m.Keyed {
			t := Target{Slug: l.Slug, Name: l.Name, URL: m.URL, Company: l.Company}
			if Check(t) == nil {
				f.Targets = append(f.Targets, t)
			}
			continue
		}
		if l.Kind == "http-api" && l.OpenAPI != "" && (l.Auth == "none" || l.Auth == "mixed") {
			t := Target{Slug: l.Slug, Name: l.Name, Company: l.Company, OpenAPI: l.OpenAPI}
			if Check(t) == nil {
				f.Targets = append(f.Targets, t)
			}
			continue
		}
		origin, ok := held[l.Slug]
		if !ok {
			// nothing the lab can reach, so its package when it has one
			if l.Kind == "mcp" && slices.Contains(l.Transports, "stdio") {
				var how connect
				json.Unmarshal(l.Connect, &how)
				if x, ok := localOf(l.Packages, how); ok {
					x.Slug, x.Name, x.Company = l.Slug, l.Name, l.Company
					if CheckLocal(x) == nil {
						f.Local = append(f.Local, x)
					}
				}
			}
			continue
		}
		t := Target{Slug: l.Slug, Name: l.Name, Company: l.Company}
		if m != nil && m.URL != "" {
			if at, err := seal.Origin(m.URL); err == nil && at == origin {
				t.URL = m.URL
			}
		}
		if t.URL == "" {
			if l.Kind != "http-api" || l.OpenAPI == "" {
				continue
			}
			t.OpenAPI = l.OpenAPI
		}
		if Check(t) == nil {
			f.Targets = append(f.Targets, t)
		}
	}
	return f, api.Next, api.Version, nil
}

// FromIndex makes a list from Anchor Terminal's /api/v1/indexed.json: every MCP server in the index
// whose hosted address the site's probe found answering and listing its tools without a key. The
// index's listings aren't reviewed, so their results tell the site which of them work before anyone
// reads them. One that duplicates a reviewed listing (reviewedListing) is left to that listing.
func FromIndex(r io.Reader, now time.Time) (File, error) {
	f := File{V: Version, Made: now.UTC()}
	var ix struct {
		Listings []struct {
			Slug            string          `json:"slug"`
			Name            string          `json:"name"`
			Kind            string          `json:"kind"`
			Vendor          string          `json:"vendor"`
			Endpoint        string          `json:"endpoint"`
			ReviewedListing json.RawMessage `json:"reviewedListing"` // the reviewed listing it duplicates, when it does
			MCPTools        *probe          `json:"mcpTools"`
		} `json:"listings"`
	}
	if err := json.NewDecoder(r).Decode(&ix); err != nil {
		return f, fmt.Errorf("not the API's indexed.json: %w", err)
	}
	if len(ix.Listings) == 0 {
		return f, errors.New("the index listed nothing")
	}
	for _, l := range ix.Listings {
		m := l.MCPTools
		dup := len(l.ReviewedListing) > 0 && string(l.ReviewedListing) != "null"
		if l.Kind != "mcp" || dup || m == nil || m.Status != "ok" || m.Keyed {
			continue
		}
		url := m.URL
		if url == "" {
			url = l.Endpoint
		}
		name := l.Name
		if len(name) > 120 {
			name = name[:120]
		}
		t := Target{Slug: l.Slug, Name: name, URL: url, Index: true}
		if companyOK.MatchString(l.Vendor) {
			t.Company = l.Vendor
		}
		if Check(t) == nil {
			f.Targets = append(f.Targets, t)
		}
	}
	sort.Slice(f.Targets, func(i, j int) bool { return f.Targets[i].Slug < f.Targets[j].Slug })
	return f, nil
}

// Merge puts b's targets after a's, leaving out any slug a already has, so a reviewed listing keeps
// its place and its address when the index names the same server.
func Merge(a, b File) File {
	seen := map[string]bool{}
	for _, t := range a.Targets {
		seen[t.Slug] = true
	}
	for _, t := range b.Targets {
		if !seen[t.Slug] {
			seen[t.Slug] = true
			a.Targets = append(a.Targets, t)
		}
	}
	return a
}

// probe is what the site's probe found at a listing's hosted MCP server.
type probe struct {
	URL    string `json:"url"`
	Status string `json:"status"`
	Keyed  bool   `json:"keyed"`
}
