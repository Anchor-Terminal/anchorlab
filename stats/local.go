package stats

import (
	"cmp"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	inpens "github.com/Anchor-Terminal/anchorlab/local"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

// Local is how the servers that run on their user's own machine have done, all together. Each one's result is
// at /v1/local: over a hundred of them would fill the stats, which the site reads every few seconds and
// takes 256 KB of.
type Local struct {
	Servers int          `json:"servers"` // on the list
	Tested  int          `json:"tested"`
	Work    int          `json:"work"` // start and list their tools
	Need    int          `json:"need"` // can't here, for want of something a pen hasn't got
	Recipes int          `json:"recipes"`
	Calls   inpens.Calls `json:"calls"` // of all their latest tests
	// Walls says the lab's own program found no way out of a pen when it last looked. Nobody's package is run
	// otherwise
	Walls   bool      `json:"walls"`
	WallsAt time.Time `json:"wallsAt,omitzero"`
}

// LocalListVersion names the format of /v1/local.
const LocalListVersion = "anchor-lab-local-list/1"

// LocalList is the latest result of each of them, by slug. A result is numbers and words from package local's
// lists, and its name and package are the list's. What a server printed, the addresses it looked up
// and how it's started stay on the box.
type LocalList struct {
	V       string          `json:"v"`
	At      time.Time       `json:"at"`
	Results []inpens.Result `json:"results"`
}

func (sv *Server) local(w http.ResponseWriter) {
	out := LocalList{V: LocalListVersion, At: time.Now().UTC(), Results: []inpens.Result{}}
	if f, _, err := targets.Load(filepath.Join(sv.Config.State, "inbox", "targets.json")); err == nil {
		_, out.Results = localServers(sv.Config.State, f.Local)
	}
	b, err := json.Marshal(out)
	if err != nil {
		http.Error(w, "local", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	sv.signAnswer(w, "/v1/local", b)
	w.Write(b)
}

// localServers is the count of them, nil when the list has none, and each one's latest result.
func localServers(state string, list []targets.Local) (*Local, []inpens.Result) {
	each := []inpens.Result{}
	if len(list) == 0 {
		return nil, each
	}
	store := inpens.In(state)
	w := store.LoadWalls()
	out := &Local{Servers: len(list), Walls: w.Stand(), WallsAt: w.At}
	latest := store.Latest()
	for _, t := range list {
		if rec := store.LoadRecipe(t.Slug); rec != nil && rec.Package == t.Package {
			out.Recipes++
		}
		r, ok := latest[t.Slug]
		if !ok || r.Package != t.Package {
			continue
		}
		out.Tested++
		switch r.Status {
		case inpens.Works:
			out.Work++
		case inpens.Needs:
			out.Need++
		}
		c := &out.Calls
		c.Made += r.Calls.Made
		c.Right += r.Calls.Right
		c.Differs += r.Calls.Differs
		c.Answered += r.Calls.Answered
		c.Offline += r.Calls.Offline
		c.Failed += r.Calls.Failed
		c.Silent += r.Calls.Silent
		c.Crashed += r.Calls.Crashed
		each = append(each, r)
	}
	slices.SortFunc(each, func(a, b inpens.Result) int { return cmp.Compare(a.Slug, b.Slug) })
	return out, each
}
