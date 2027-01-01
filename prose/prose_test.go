package prose

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anchor-Terminal/anchorlab/brain"
)

var item = Item{ID: "made-up/people", Hash: "0011223344556677", Name: "Made Up API", Names: []string{"Made Up API", "Made Up"}, Head: "Who's behind it", Facts: []Fact{
	{ID: "aaaaaaaa", Text: "Made Up is a private company that had raised $12M by May 2026.", Must: true},
	{ID: "bbbbbbbb", Text: "Its founders include Ada Example and Bo Sample."},
	{ID: "cccccccc", Text: "Ada Example is its chief executive. She studied physics in Leeds.", Person: true},
	{ID: "dddddddd", Text: "Bo Sample runs engineering. He was at Nowhere Labs from 2019 to 2022.", Person: true},
}}

// says answers with each of its replies in turn, and keeps what it was told.
type says struct {
	replies []string
	heard   []string
	err     error
}

func (s *says) Chat(_ context.Context, msgs []brain.Message) (string, brain.Usage, error) {
	s.heard = append(s.heard, msgs[len(msgs)-1].Content)
	if s.err != nil {
		return "", brain.Usage{}, s.err
	}
	r := s.replies[0]
	s.replies = s.replies[1:]
	return r, brain.Usage{OutputTokens: 1}, nil
}

const good = "[1] Made Up is privately held and had raised $12M by May 2026.\n[2,3] Ada Example, who studied physics in Leeds, founded it with Bo Sample."

func TestWrite(t *testing.T) {
	now := func() time.Time { return time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC) }
	for _, c := range []struct {
		name    string
		replies []string
		failed  string
		tries   int
	}{
		{"right at once", []string{good}, "", 1},
		{"a list and some air", []string{"\n- " + strings.ReplaceAll(good, "\n", "\n\n2. ") + "\n"}, "", 1},
		{"a number that isn't there, then right", []string{strings.Replace(good, "$12M", "$21M", 1), good}, "", 2},
		{"one person's life told of the other", []string{"[1] It had raised $12M by May 2026.\n[4] Bo Sample studied in Leeds.", good}, "", 2},
		{"no facts named", []string{"It had raised $12M by May 2026.\nAda Example founded it.", good}, "", 2},
		{"a fact that isn't in the list", []string{"[1] It had raised $12M by May 2026.\n[9] Ada Example founded it.", good}, "", 2},
		{"a reason nobody gave", []string{"[1] It had raised $12M by May 2026.\n[2] Ada Example founded it, which is why Bo Sample joined.", good}, "", 2},
		{"never", []string{"[2] Ada Example founded it.\n[2] So did Bo Sample.", "No.", "[2] Ada Example founded it.\n[2] So did Bo Sample."}, WhyMissing, 3},
	} {
		m := &says{replies: c.replies}
		d, use, err := Write(context.Background(), m, "a-model", "Like a pirate.", item, now)
		if err != nil || d.Failed != c.failed || d.Tries != c.tries || (d.Failed == "") != (len(d.Sentences) == 2) || d.Hash != item.Hash || d.Voice != VoiceID("Like a pirate.") || use.OutputTokens != c.tries {
			t.Errorf("%s: %+v, %v", c.name, d, err)
		}
		if c.tries == 2 && !strings.Contains(m.heard[1], "again") {
			t.Errorf("%s: it wasn't told why: %q", c.name, m.heard[1])
		}
	}
	if _, _, err := Write(context.Background(), &says{err: errors.New("down")}, "m", "", item, now); err == nil {
		t.Error("the model's server failed and a paragraph came of it")
	}
}

// What's written is kept beside what's asked for, and a paragraph whose facts changed waits again.
func TestWaiting(t *testing.T) {
	state := t.TempDir()
	if err := os.Mkdir(filepath.Join(state, "inbox"), 0o700); err != nil {
		t.Fatal(err)
	}
	other := item
	other.ID = "made-up/lab"
	voice := ""
	waiting := func() []Item {
		v, w := Waiting(state)
		if v != voice {
			t.Errorf("the voice is %q", v)
		}
		return w
	}
	put := func(items ...Item) {
		b, _ := json.Marshal(Request{V: RequestVersion, Voice: voice, Items: items})
		if _, err := Read(b); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, "inbox", InboxFile), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if waiting() != nil || Load(state) != nil {
		t.Error("something from nothing")
	}
	put(item, other)
	if w := waiting(); len(w) != 2 || w[0].ID != item.ID {
		t.Fatalf("%+v", w)
	}
	at := time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)
	if err := Save(state, Done{ID: item.ID, Hash: item.Hash, At: at}); err != nil {
		t.Fatal(err)
	}
	if w := waiting(); len(w) != 1 || w[0].ID != other.ID {
		t.Errorf("%+v", w)
	}
	newer := item
	newer.Hash = "ffeeddccbbaa9988"
	put(newer)
	if w := waiting(); len(w) != 1 {
		t.Errorf("its facts changed: %+v", w)
	}
	if err := Save(state, Done{ID: item.ID, Hash: newer.Hash, At: at.Add(keepFor + time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if d := Load(state); len(d) != 1 || d[0].Hash != newer.Hash {
		t.Errorf("%+v", d)
	}
	if w := waiting(); len(w) != 0 {
		t.Errorf("written: %+v", w)
	}
	voice = "Like a pirate."
	put(newer)
	if w := waiting(); len(w) != 1 {
		t.Errorf("the voice changed: %+v", w)
	}
	if err := Save(state, Done{ID: item.ID, Hash: newer.Hash, Voice: VoiceID(voice), At: at.Add(keepFor + 2*time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if w := waiting(); len(w) != 0 {
		t.Errorf("written in it: %+v", w)
	}
}

func TestRead(t *testing.T) {
	for name, change := range map[string]func(*Request){
		"version":        func(r *Request) { r.V = "anchor-lab-write/9" },
		"a path":         func(r *Request) { r.Items[0].ID = "../x/people" },
		"no facts":       func(r *Request) { r.Items[0].Facts = nil },
		"too many":       func(r *Request) { r.Items = make([]Item, MaxItems+1) },
		"a voice's size": func(r *Request) { r.Voice = strings.Repeat("x", MaxVoice+1) },
		"a fact's size":  func(r *Request) { r.Items[0].Facts = []Fact{{ID: "aaaaaaaa", Text: strings.Repeat("x", MaxFact+1)}} },
	} {
		r := Request{V: RequestVersion, Items: []Item{item}}
		change(&r)
		b, _ := json.Marshal(r)
		if _, err := Read(b); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// The voice is the site's when it sends one, and the rules a program checks are ours after either.
func TestSystem(t *testing.T) {
	for voice, want := range map[string]string{"": plainVoice, "Like a pirate.": "Like a pirate."} {
		s := system(voice)
		if !strings.HasPrefix(s, purpose) || !strings.Contains(s, want) || !strings.HasSuffix(s, rules) {
			t.Errorf("%q: %s", voice, s)
		}
	}
	if VoiceID("") != "" || VoiceID("a") == VoiceID("b") {
		t.Error("a voice's id")
	}
}
