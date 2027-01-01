package pkgs

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
)

// A package can ship npm-shrinkwrap.json, which says to the file what it comes with, and npm follows it.

type lockEntry struct {
	Version   string               `json:"version"`
	Resolved  string               `json:"resolved"`
	Integrity string               `json:"integrity"`
	Dev       bool                 `json:"dev"`
	Optional  bool                 `json:"optional"`
	Link      bool                 `json:"link"`
	InBundle  bool                 `json:"inBundle"`
	Bundled   bool                 `json:"bundled"`
	OS        json.RawMessage      `json:"os"`
	CPU       json.RawMessage      `json:"cpu"`
	Libc      json.RawMessage      `json:"libc"`
	Deps      map[string]lockEntry `json:"dependencies"` // the first form of lock file nests them
}

var lockPath = regexp.MustCompile(`^(?:node_modules/(?:@[a-zA-Z0-9~-][a-zA-Z0-9._~-]*/)?[a-zA-Z0-9_~-][a-zA-Z0-9._~-]*(?:/|$))+$`)

// locked reads the lock file in a package. nil when it turns out to have none, or one that can't be
// followed, and then its dependencies are worked out as any other's.
func (r *Registry) locked(ctx context.Context, v *npmVersion, env Env) ([]File, error) {
	f := File{Name: v.Name + "@" + v.Version, URL: v.Dist.Tarball, Sum: integrity(v.Dist.Integrity, v.Dist.Shasum)}
	if err := os.MkdirAll(r.Dir, 0o750); err != nil {
		return nil, err
	}
	at, _, err := r.fetch(ctx, f)
	if err != nil {
		return nil, err
	}
	b, err := oneFile(at, "npm-shrinkwrap.json", maxMeta)
	if err != nil || b == nil {
		return nil, nil
	}
	var lock struct {
		Packages map[string]json.RawMessage `json:"packages"`
		Deps     map[string]lockEntry       `json:"dependencies"`
	}
	if json.Unmarshal(b, &lock) != nil {
		return nil, nil
	}
	all := map[string]lockEntry{}
	for at, raw := range lock.Packages {
		var e struct {
			lockEntry
			Deps json.RawMessage `json:"dependencies"` // ranges here, not entries
		}
		if at != "" && json.Unmarshal(raw, &e) == nil {
			all[at] = e.lockEntry
		}
	}
	if len(lock.Packages) == 0 {
		flatten(lock.Deps, "", all, 0)
	}
	out := []File{}
	for at, e := range all {
		if e.Dev || e.Link || e.InBundle || e.Bundled {
			continue
		}
		name := at[strings.LastIndex(at, "node_modules/")+len("node_modules/"):]
		x := npmVersion{Name: name, OS: e.OS, CPU: e.CPU, Libc: e.Libc}
		if !x.runs(env) {
			continue
		}
		sum := integrity(e.Integrity, "")
		if !lockPath.MatchString(at) || sum == "" || !r.allowed(e.Resolved) {
			if e.Optional {
				continue
			}
			return nil, refuse(Unsupported, "the lock file of %s has %.80q from somewhere other than npm", v.Name, name)
		}
		out = append(out, File{Name: fmt.Sprintf("%s@%.60s", name, e.Version), URL: e.Resolved, Sum: sum, Path: path.Clean(at)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func flatten(deps map[string]lockEntry, under string, out map[string]lockEntry, deep int) {
	if deep > 30 {
		return
	}
	for name, e := range deps {
		at := under + "node_modules/" + name
		out[at] = e
		flatten(e.Deps, at+"/", out, deep+1)
	}
}

// oneFile reads one file from the top folder of a package's archive, nil for none. It's the only
// thing the harness itself opens of a package, and it's data: everything else is unpacked in the pen.
func oneFile(archive, name string, most int64) ([]byte, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	t := tar.NewReader(io.LimitReader(z, 2<<30))
	for range 200000 {
		h, err := t.Next()
		if err != nil {
			return nil, nil
		}
		dir, base := path.Split(path.Clean(h.Name))
		if h.Typeflag != tar.TypeReg || base != name || strings.Count(dir, "/") != 1 {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(t, most+1))
		if err != nil || int64(len(b)) > most {
			return nil, err
		}
		return b, nil
	}
	return nil, nil
}
