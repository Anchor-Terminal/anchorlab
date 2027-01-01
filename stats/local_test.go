package stats

import (
	"strings"
	"testing"
	"time"

	inpens "github.com/Anchor-Terminal/anchorlab/local"
	"github.com/Anchor-Terminal/anchorlab/targets"
)

func TestLocalServers(t *testing.T) {
	state := t.TempDir()
	if s, each := localServers(state, nil); s != nil || each == nil {
		t.Error("a box with none says something")
	}
	var list []targets.Local
	for _, s := range []string{"b", "a", "c", "d"} {
		list = append(list, targets.Local{Slug: s, Name: s, Registry: "npm", Package: s + "-mcp"})
	}
	store := inpens.In(state)
	store.SaveWalls(inpens.Walls{At: time.Now()})
	store.SaveRecipe(inpens.Recipe{V: inpens.RecipeVersion, Slug: "a", Package: "a-mcp"})
	for _, r := range []inpens.Result{
		{Slug: "a", Package: "a-mcp", Status: inpens.Works, Calls: inpens.Calls{Made: 3, Right: 2, Offline: 1}},
		{Slug: "b", Package: "b-mcp", Status: inpens.Needs, Why: inpens.Service},
		{Slug: "c", Package: "another", Status: inpens.Works}, // the listing names another package now
		{Slug: "gone", Package: "gone", Status: inpens.Works},
	} {
		r.V = inpens.Version
		if err := store.Save(r); err != nil {
			t.Fatal(err)
		}
	}
	got, each := localServers(state, list)
	if got.Servers != 4 || got.Tested != 2 || got.Work != 1 || got.Need != 1 || got.Recipes != 1 || !got.Walls || got.Calls.Right != 2 || len(each) != 2 || each[0].Slug != "a" {
		t.Errorf("%+v", got)
	}
	store.SaveWalls(inpens.Walls{At: time.Now(), Wrong: []string{strings.Repeat("x", 9)}})
	if got, _ := localServers(state, list); got.Walls {
		t.Error("walls that don't stand do")
	}
}
