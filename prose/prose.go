// Package prose has the model write a paragraph about a listing for the site, from facts the site sends.
//
// The model sees nothing else: no tool's description, no answer, no page. The facts are the site's own
// sentences, already on its pages, and every sentence the model writes names the facts it rests on. check
// holds it to them, and a paragraph that fails is asked for again, told why, a few times at most.
//
// What goes back is a model's words, the only ones this lab sends the site. DESIGN.md, "The lab writes what a
// listing is, from the site's facts", has why that's safe here and nowhere else.
package prose

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Anchor-Terminal/anchorlab/brain"
	"github.com/Anchor-Terminal/anchorlab/plain"
)

// The formats, contracts with the site: what it asks for, and what it gets.
const (
	RequestVersion = "anchor-lab-write/1"
	WrittenVersion = "anchor-lab-written/1"
)

// Limits on what's taken.
const (
	MaxItems = 60
	MaxFacts = 16
	MaxFact  = 1600      // bytes
	MaxBody  = 512 << 10 // the request
	MaxVoice = 8 << 10
	Tries    = 3 // at one paragraph
)

// Request is the paragraphs the site wants, the ones it wants first at the top. It takes the place of the
// one before it.
type Request struct {
	V string `json:"v"`
	// Voice is how the site wants them to sound, in its own words, in place of this package's (plainVoice). A
	// paragraph written in another voice is written again
	Voice string `json:"voice,omitempty"`
	Items []Item `json:"items"`
}

// Item is one paragraph.
type Item struct {
	ID    string   `json:"id"`   // the site's own name for it
	Hash  string   `json:"hash"` // of the facts, sent back as it came
	Name  string   `json:"name"` // what it's about
	Names []string `json:"names"`
	Head  string   `json:"head"` // the heading it goes under
	Facts []Fact   `json:"facts"`
}

// Fact is one true sentence.
type Fact struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Must   bool   `json:"must,omitempty"`   // the paragraph can't leave it out
	Person bool   `json:"person,omitempty"` // about one person: a sentence rests on one of these at most
}

// Done is a paragraph that was written, or why there isn't one.
type Done struct {
	ID        string     `json:"id"`
	Hash      string     `json:"hash"`
	Model     string     `json:"model"`
	Voice     string     `json:"voice,omitempty"` // the VoiceID of the one it was asked for in, "" for this package's own
	At        time.Time  `json:"at"`
	Sentences []Sentence `json:"sentences,omitempty"`
	Failed    string     `json:"failed,omitempty"` // a Why word, when no try held
	Tries     int        `json:"tries"`
	Ms        int64      `json:"ms"`
}

// Written is what GET /v1/write answers.
type Written struct {
	V       string    `json:"v"`
	At      time.Time `json:"at"`
	Waiting int       `json:"waiting"`
	Voices  bool      `json:"voices"` // a request can carry a voice, which a lab from before 2 January 2027 passes over
	Done    []Done    `json:"done"`
}

// ErrRequest is a request that isn't one.
var ErrRequest = errors.New("not a request for paragraphs this lab reads")

var (
	idOK   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}/[a-z]{1,20}$`)
	hashOK = regexp.MustCompile(`^[0-9a-f]{8,64}$`)
)

// Read reads a request and checks it.
func Read(b []byte) (Request, error) {
	var r Request
	if len(b) > MaxBody || json.Unmarshal(b, &r) != nil || r.V != RequestVersion || len(r.Items) > MaxItems || len(r.Voice) > MaxVoice || !utf8.ValidString(r.Voice) {
		return Request{}, ErrRequest
	}
	short := func(s string, most int) bool { return s != "" && len(s) <= most && utf8.ValidString(s) }
	for _, it := range r.Items {
		if !idOK.MatchString(it.ID) || !hashOK.MatchString(it.Hash) || !short(it.Name, 200) || !short(it.Head, 80) || len(it.Names) > 8 || len(it.Facts) == 0 || len(it.Facts) > MaxFacts {
			return Request{}, ErrRequest
		}
		for _, n := range it.Names {
			if !short(n, 200) {
				return Request{}, ErrRequest
			}
		}
		for _, f := range it.Facts {
			if !hashOK.MatchString(f.ID) || !short(f.Text, MaxFact) {
				return Request{}, ErrRequest
			}
		}
	}
	return r, nil
}

// VoiceID names a voice by what it says, as the site does.
func VoiceID(voice string) string {
	if voice == "" {
		return ""
	}
	h := sha256.Sum256([]byte(voice))
	return hex.EncodeToString(h[:6])
}

// system is the whole instruction: what it's for, how to sound, and the rules a program checks. The rules come
// last and are ours whatever the voice says.
func system(voice string) string {
	if voice == "" {
		voice = plainVoice
	}
	return purpose + "\n\n" + strings.TrimSpace(voice) + "\n\n" + rules
}

const plainVoice = `Write like a person explaining it to a colleague. Plain words, contractions, sentences of different lengths that lead into each other. Don't list the facts one after another: join the ones that belong together and leave out what a reader wouldn't miss. Don't sell it, and don't soften what's bad.`

const purpose = `You write one short paragraph for a page on Anchor Terminal, an independent directory that grades the tools AI agents use. You're given numbered facts. They're all you know: nothing from memory, nothing guessed.`

const rules = `Write one sentence a line, in British spelling. Start each line with the numbers of the facts it rests on, in square brackets:
[1,4] The sentence.

Rules, checked by a program:
- Every sentence rests on at least one fact, and says nothing its facts don't say.
- Numbers, names and dates are copied as the facts have them.
- No reason the facts don't give: no because, no that's why.
- The grade out of 100 and the review agents' rating out of 5 are never in one sentence.
- No endpoints or parameters. No links, quotation marks, lists, headings or dashes used as commas.
- Each sentence ends with a full stop.
- These words are never used: provides, offers, features, delivers, robust, seamless, comprehensive, leverages, exactly, really, notably, moreover. Say "has", "is", "does" or "lets you" instead.
Reply with the lines and nothing else.`

// Brain is the model.
type Brain interface {
	Chat(ctx context.Context, msgs []brain.Message) (string, brain.Usage, error)
}

func ask(it Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "What it's about: %s\nThe heading the paragraph goes under: %s\n\nThe facts:\n", plain.Line(it.Name), plain.Line(it.Head))
	people := 0
	for i, f := range it.Facts {
		b.WriteString(strconv.Itoa(i+1) + ". " + plain.Line(f.Text))
		if f.Must {
			b.WriteString(" (this one has to be in it)")
		}
		if f.Person {
			people++
		}
		b.WriteString("\n")
	}
	if people > 1 {
		b.WriteString("\nThe facts about people are about one person each. A sentence rests on one of those at most.\n")
	}
	least := min(MinSentences, len(it.Facts))
	fmt.Fprintf(&b, "\nWrite %d to %d sentences, %d characters in all at most.", least, min(MaxSentences, max(least, len(it.Facts))), MaxParagraph-150)
	return b.String()
}

// Write has the model write one. An error is the model's server failing, or the work being stopped, and says
// nothing about the paragraph.
func Write(ctx context.Context, b Brain, model, voice string, it Item, now func() time.Time) (d Done, use brain.Usage, err error) {
	began := now()
	d = Done{ID: it.ID, Hash: it.Hash, Model: model, Voice: VoiceID(voice)}
	msgs := []brain.Message{{Role: "system", Content: system(voice)}, {Role: "user", Content: ask(it)}}
	for d.Tries < Tries {
		reply, u, err := b.Chat(ctx, msgs)
		use.PromptTokens += u.PromptTokens
		use.OutputTokens += u.OutputTokens
		if err != nil {
			return d, use, err
		}
		d.Tries++
		ss := lines(reply, it.Facts)
		bad := check(it, ss)
		if bad == nil {
			d.Sentences, d.Failed = ss, ""
			break
		}
		d.Failed = Why(bad)
		msgs = append(msgs, brain.Message{Role: "assistant", Content: reply}, brain.Message{Role: "user", Content: tell(bad) + " Write the whole paragraph again, one sentence a line, each starting with its facts' numbers in square brackets."})
	}
	d.At, d.Ms = now().UTC().Truncate(time.Second), now().Sub(began).Milliseconds()
	return d, use, nil
}

// tell is what the model hears of a paragraph that didn't hold.
func tell(err error) string {
	var r *Refused
	if !errors.As(err, &r) {
		return "That didn't pass."
	}
	switch r.Why {
	case WhyShape:
		return "That isn't the shape asked for (" + r.What + ")."
	case WhyFacts:
		return "A sentence has to rest on facts from the list, and on one about a person at most (" + r.What + ")."
	case WhyNumber:
		return "A number there isn't in the facts that sentence names (" + r.What + ")."
	case WhyName:
		return "A name there isn't in the facts that sentence names (" + r.What + ")."
	case WhyNot:
		return "That sentence says the opposite of its facts, or says not where they don't (" + r.What + ")."
	case WhyPraise:
		return "That word isn't one we use (" + r.What + ")."
	case WhyLoose:
		return "Too little of that sentence is in the facts it names (" + r.What + ")."
	case WhyCause:
		return "No fact gives that reason (" + r.What + "). Say the two things and leave out the why."
	case WhyMissing:
		return "It left out a fact that has to be in it (" + r.What + ")."
	}
	return "It says the same thing twice."
}

var reLine = regexp.MustCompile(`^(?:[-*•]\s+|\d{1,2}[.)]\s+)?\[([0-9 ,]{1,40})\]\s*(.+)$`)

// lines reads a reply: a sentence a line, each with its facts. A line without them is a sentence that rests on
// nothing, which check turns down.
func lines(reply string, facts []Fact) []Sentence {
	var out []Sentence
	for l := range strings.Lines(reply) {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		s := Sentence{Text: l}
		if m := reLine.FindStringSubmatch(l); m != nil {
			s.Text = strings.TrimSpace(m[2])
			for _, n := range strings.FieldsFunc(m[1], func(r rune) bool { return r == ',' || r == ' ' }) {
				i, _ := strconv.Atoi(n)
				id := "none"
				if i >= 1 && i <= len(facts) {
					id = facts[i-1].ID
				}
				if !slices.Contains(s.Facts, id) {
					s.Facts = append(s.Facts, id)
				}
			}
		}
		out = append(out, s)
	}
	return out
}

func text(ss []Sentence) string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Text)
	}
	return strings.Join(out, " ")
}

// What's kept: the site's latest request in the inbox, which the stats service writes, and what was written
// under the state's write/, which the harness does.

const (
	keepDone = 400
	keepFor  = 14 * 24 * time.Hour
)

// InboxFile is the name of the request in the inbox.
const InboxFile = "write.json"

// Asked is the site's latest request, empty when there's none.
func Asked(state string) Request {
	b, err := os.ReadFile(filepath.Join(state, "inbox", InboxFile))
	if err != nil {
		return Request{}
	}
	r, err := Read(b)
	if err != nil {
		return Request{}
	}
	return r
}

func doneFile(state string) string { return filepath.Join(state, "write", "done.json") }

// Load is what has been written, oldest first.
func Load(state string) []Done {
	b, err := os.ReadFile(doneFile(state))
	var out []Done
	if err != nil || json.Unmarshal(b, &out) != nil {
		return nil
	}
	return out
}

// Waiting is what's asked for and not written yet, and the voice to write it in. One written in another voice
// waits again.
func Waiting(state string) (voice string, items []Item) {
	r := Asked(state)
	id, have := VoiceID(r.Voice), map[string]bool{}
	for _, d := range Load(state) {
		have[d.ID+" "+d.Hash+" "+d.Voice] = true
	}
	for _, it := range r.Items {
		if !have[it.ID+" "+it.Hash+" "+id] {
			items = append(items, it)
		}
	}
	return r.Voice, items
}

// Save keeps one, in place of an older one of the same name, and lets go of the oldest.
func Save(state string, d Done) error {
	all := slices.DeleteFunc(Load(state), func(o Done) bool { return o.ID == d.ID || d.At.Sub(o.At) > keepFor })
	all = append(all, d)
	all = all[max(0, len(all)-keepDone):]
	b, err := json.Marshal(all)
	if err != nil {
		return err
	}
	path := doneFile(state)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".done-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(b)
	if err := errors.Join(werr, tmp.Chmod(0o640), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
