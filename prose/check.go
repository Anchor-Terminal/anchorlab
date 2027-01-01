// How a paragraph is held to its facts. The site has the same rules (internal/about in its own, private,
// repository) and holds every paragraph to them again before it shows one: what's here lets the model try
// again at once when it gets one wrong. Two copies that drift apart cost a few wasted tries and nothing else.
package prose

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Sentence is one the model wrote, with the ids of the facts it rests on.
type Sentence struct {
	Text  string   `json:"text"`
	Facts []string `json:"facts"`
}

// What a paragraph may be.
const (
	MinSentences, MaxSentences = 2, 6
	MinSentence, MaxSentence   = 15, 250 // characters
	MaxParagraph               = 900
	minShare                   = 0.4 // of a sentence's own words, how many have to be in its facts
)

// The reasons a paragraph is turned down, each a fixed word the admin page counts.
const (
	WhyShape    = "shape"    // too long, too short, a list, a link or a mark that isn't prose
	WhyFacts    = "facts"    // a sentence with no fact, one that isn't there any more, or two people's
	WhyNumber   = "number"   // a number its facts don't have
	WhyName     = "name"     // a name its facts don't have
	WhyNot      = "not"      // it says not where its facts don't, or the other way round
	WhyPraise   = "praise"   // a seller's word its facts don't have
	WhyLoose    = "loose"    // most of its words are nowhere in its facts
	WhyCause    = "cause"    // a reason its facts don't give
	WhyMissing  = "missing"  // leaves out a fact it has to have
	WhyRepeated = "repeated" // the same sentence twice
)

// Refused is why a paragraph was turned down: one of the words above, and what was wrong with what.
type Refused struct{ Why, What string }

func (r *Refused) Error() string { return r.Why + ": " + r.What }

// Why is an error's word, "" for none.
func Why(err error) string {
	var r *Refused
	if errors.As(err, &r) {
		return r.Why
	}
	return ""
}

var (
	reNum  = regexp.MustCompile(`\d[\d,]*(?:\.\d+)*`)
	reWord = regexp.MustCompile(`[\p{L}\p{N}]+(?:['’.\-_/&+][\p{L}\p{N}]+)*`)
	// reMarks is what has no place in a line of prose: links, Markdown, HTML, quotation marks (nobody is being
	// quoted), dashes our style doesn't use, and brackets a fact number would be left in
	reMarks = regexp.MustCompile("https?:|www\\.|[<>*#`|\\[\\]{}\"“”\u2014]|\\.\\.|…")
)

var (
	// reIdent is an endpoint or a parameter. They're in the facts from the research and have no place in a
	// paragraph for somebody who hasn't met the tool yet
	reIdent = regexp.MustCompile(`(?:^|\s)/[a-z]|\?[a-z]+=|\b(?:GET|POST|PUT|PATCH|DELETE) /`)
	// reCause says one thing is so because of another, and reCauseToo is how a fact may have said it in other words
	reCause    = regexp.MustCompile(`(?i)\b(?:because|is why|that's why|the reason|due to|owing to|thanks to|as a result|led to)\b`)
	reCauseToo = regexp.MustCompile(`(?i)\b(?:since|so|after|caused|from)\b`)
	reOutOf5   = regexp.MustCompile(`\bout of (?:5|five)\b`)
	reGrade    = regexp.MustCompile(`(?i)\b(?:grade|graded|scores?|scored)\b`)
)

// check says whether a paragraph holds: nil, or a *Refused.
func check(it Item, ss []Sentence) error {
	if n := len(ss); n < min(MinSentences, len(it.Facts)) || n > MaxSentences {
		return &Refused{WhyShape, fmt.Sprintf("%d sentences", n)}
	}
	if utf8.RuneCountInString(text(ss)) > MaxParagraph {
		return &Refused{WhyShape, "the paragraph is too long"}
	}
	by, used, said := map[string]Fact{}, map[string]bool{}, map[string]bool{}
	for _, f := range it.Facts {
		by[f.ID] = f
	}
	free := set(tokens(strings.Join(append(slices.Clone(it.Names), always...), " ")))
	for _, s := range ss {
		if said[s.Text] {
			return &Refused{WhyRepeated, s.Text}
		}
		said[s.Text] = true
		var on []Fact
		people := 0
		for _, id := range s.Facts {
			f, ok := by[id]
			if !ok {
				return &Refused{WhyFacts, "rests on a fact that isn't there: " + s.Text}
			}
			if f.Person {
				people++
			}
			used[id] = true
			on = append(on, f)
		}
		if len(on) == 0 || people > 1 {
			return &Refused{WhyFacts, fmt.Sprintf("rests on %d facts, %d of them about people: %s", len(on), people, s.Text)}
		}
		if err := sentence(s.Text, on, free); err != nil {
			return err
		}
	}
	for _, f := range it.Facts {
		if f.Must && !used[f.ID] {
			return &Refused{WhyMissing, f.Text}
		}
	}
	return nil
}

func sentence(s string, on []Fact, free map[string]bool) error {
	n := utf8.RuneCountInString(s)
	first, _ := utf8.DecodeRuneInString(s)
	if n < MinSentence || n > MaxSentence || reMarks.MatchString(s) || strings.ContainsFunc(s, unicode.IsControl) ||
		!strings.HasSuffix(s, ".") || !unicode.IsUpper(first) && !unicode.IsDigit(first) && !free[strings.ToLower(firstWord(s))] {
		return &Refused{WhyShape, s}
	}
	var all strings.Builder
	for _, f := range on {
		all.WriteString(f.Text + " ")
	}
	said := all.String()
	words := set(tokens(said))

	nums := map[string]bool{}
	for _, x := range reNum.FindAllString(said, -1) {
		nums[number(x)] = true
	}
	for w := range words {
		if d := inWords[w]; d != "" {
			nums[d] = true
		}
	}
	for _, x := range reNum.FindAllString(s, -1) {
		if x = number(x); !nums[x] && !free[x] {
			return &Refused{WhyNumber, x + " in: " + s}
		}
	}

	if x := reIdent.FindString(s); x != "" || strings.Count(s, "_") > 1 {
		return &Refused{WhyShape, "names only a program would use: " + s}
	}
	if reCause.MatchString(s) && !reCause.MatchString(said) && !reCauseToo.MatchString(said) {
		return &Refused{WhyCause, strings.ToLower(reCause.FindString(s)) + " in: " + s}
	}
	// the grade is out of 100 and ours. What the review agents give is out of 5 and theirs
	if reOutOf5.MatchString(s) && reGrade.MatchString(s) {
		return &Refused{WhyFacts, "the grade and the review agents' rating are two things: " + s}
	}

	own, held := 0, 0
	for i, w := range reWord.FindAllString(s, -1) {
		low := strings.ToLower(w)
		if d := inWords[low]; d != "" && !nums[d] {
			return &Refused{WhyNumber, low + " in: " + s}
		}
		known := words[low] || free[low] || near(low, words)
		r, _ := utf8.DecodeRuneInString(w)
		// a capital inside a sentence is a name. One that opens it is a name unless it's an everyday word
		named := strings.ContainsFunc(w, unicode.IsUpper) && (i > 0 || strings.ContainsFunc(w[utf8.RuneLen(r):], unicode.IsUpper))
		if i == 0 && !named && !known && !everyday[low] && !small[low] && !opens[low] && inWords[low] == "" {
			named = true
		}
		if named && !called(low, words, free) && !everyday[low] && !opens[low] && inWords[low] == "" && !small[low] {
			return &Refused{WhyName, w + " in: " + s}
		}
		if praise[low] && !words[low] {
			return &Refused{WhyPraise, low + " in: " + s}
		}
		if len(low) > 3 && !small[low] && !everyday[low] && reNum.FindString(low) == "" {
			own++
			if known || parts(low, words, free) {
				held++
			}
		}
	}
	if own > 3 && float64(held) < minShare*float64(own) {
		return &Refused{WhyLoose, fmt.Sprintf("%d of %d words in: %s", held, own, s)}
	}
	// said without a not where every fact it rests on has one, or with one where none has, it means the opposite
	with, without := 0, 0
	for _, f := range on {
		if negative(f.Text) {
			with++
		} else {
			without++
		}
	}
	if no := negative(s); no && with == 0 || !no && without == 0 {
		return &Refused{WhyNot, s}
	}
	return nil
}

func firstWord(s string) string { return reWord.FindString(s) }

// number is one as it's compared: 1,129 and 1129 are the same, and so are 90 and 90.0.
func number(s string) string {
	s = strings.ReplaceAll(s, ",", "")
	if strings.Count(s, ".") == 1 {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// tokens are a text's words in lower case, one with a joint in it both whole and in its parts.
func tokens(s string) []string {
	var out []string
	for _, w := range reWord.FindAllString(s, -1) {
		w = strings.ToLower(strings.ReplaceAll(w, "’", "'"))
		out = append(out, w)
		if f := strings.FieldsFunc(w, joint); len(f) > 1 {
			out = append(out, f...)
		}
	}
	return out
}

func joint(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }

func set(ws []string) map[string]bool {
	m := make(map[string]bool, len(ws))
	for _, w := range ws {
		m[w] = true
	}
	return m
}

// parts says every part of a word with a joint in it is known: Bryk's, London-based.
func parts(w string, in ...map[string]bool) bool {
	f := strings.FieldsFunc(strings.ReplaceAll(w, "’", "'"), joint)
	if len(f) < 2 {
		return false
	}
	for _, x := range f {
		if x == "s" || small[x] || everyday[x] {
			continue
		}
		if !slices.ContainsFunc(in, func(m map[string]bool) bool { return m[x] || near(x, m) }) {
			return false
		}
	}
	return true
}

// near says a word of the facts is this one with another ending: scored and scores, confident and confidence.
func near(w string, in map[string]bool) bool {
	if in[w+"s"] || in[strings.TrimSuffix(w, "s")] {
		return true
	}
	for x := range in {
		n := 0
		for n < len(x) && n < len(w) && x[n] == w[n] {
			n++
		}
		if n >= 4 && n*10 >= 6*max(len(x), len(w)) {
			return true
		}
	}
	return false
}

// called says a name is one of the facts', letter for letter but for a plural or a possessive: a name that only
// looks like one of them is another name.
func called(w string, in ...map[string]bool) bool {
	w = strings.ReplaceAll(w, "’", "'")
	has := func(x string) bool {
		x = strings.TrimSuffix(x, "'s")
		return slices.ContainsFunc(in, func(m map[string]bool) bool { return m[x] || m[strings.TrimSuffix(x, "s")] || m[x+"s"] })
	}
	if has(w) {
		return true
	}
	f := strings.FieldsFunc(w, joint)
	return len(f) > 1 && !slices.ContainsFunc(f, func(x string) bool { return !has(x) && x != "s" && !small[x] && !everyday[x] })
}

var reNegative = regexp.MustCompile(`(?i)\b(?:no|not|never|none|nobody|nothing|neither|nor|without|cannot|lacks?|lacking|missing|unchecked|untested|unknown|unclear|unanswered|whether)\b|n['’]t\b`)

func negative(s string) bool { return reNegative.MatchString(s) }

// always are names any paragraph may use.
var always = []string{"Anchor Terminal", "AI", "API", "APIs", "MCP", "CLI", "SDK", "I"}

var inWords = map[string]string{"two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9", "ten": "10",
	"eleven": "11", "twelve": "12", "thirteen": "13", "fourteen": "14", "fifteen": "15", "sixteen": "16", "seventeen": "17", "eighteen": "18", "nineteen": "19",
	"twenty": "20", "thirty": "30", "forty": "40", "fifty": "50", "hundred": "100", "thousand": "1000", "million": "1000000", "billion": "1000000000", "trillion": "1000000000000"}

// small are words that say nothing on their own, and everyday ones a writer needs to join facts up. Neither
// counts for or against a sentence.
var small = set(strings.Fields(`a an the this that these those it its it's they their them he his him she her hers we our ours us you your who whom whose which what when
where why how and or but so as if then than though although while because since until before after during once of in on at by for from to into onto over under
with within without through between among across about around against along per via up down out off is are was were be been being has have had having does did do done
can could may might must shall should will would also too both each every either neither not no nor all any some such same other others another own only just more most
less least very still yet already again there here now one ones`))

var everyday = set(strings.Fields(`works working work worked uses using used use lets let gives give given gave takes take taken took makes make made comes come came
goes going runs running run ran needs need needed means gets get got keeps keep kept puts shows show showed shown says said tells found find finds call calls called
people person someone anyone team teams company companies tool tools product products service services server servers listing grade graded score scored scores mark marks
lab model models test tested tests agent agents time times way ways part parts thing things kind first second last next well like including includes include built builds
build covers holds starts start started ends read reads reading checked check checks couldn't didn't doesn't don't wasn't weren't isn't aren't won't haven't hasn't
behind beyond instead rather together apart between overall across several many much few lot half quarter whole able available based down left leaves leave high highest low lowest
strong stronger strongest weak weaker weakest points point category categories research sources source pages page evidence confidence answer answers answered question questions
however meanwhile altogether suits suit suited fits fit aimed aims mainly mostly alongside besides sits stands does day days week weeks month months year years`))

// opens are words that start a sentence with a capital and aren't names.
var opens = set(strings.Fields(`results searches queries requests security privacy pricing prices payments payment reliability documentation docs schemas reviews reviewers
founders investors backers staff engineers developers businesses buyers customers users readers outside inside past nothing nobody everything everyone anything anyone
its our their most many some few half both each every free paid private public open hosted local once twice still yet today besides beyond despite given according
agents tools calls results data support access sign signing keys key accounts account errors limits rate testing tested released launched built based founded run owned
made used known aimed available money funding version versions updates changes`))

// praise is a seller's: a sentence has one only when a fact it rests on does. The second half are words the
// site's own style doesn't use, which models reach for.
var praise = set(strings.Fields(`best leading fastest easiest powerful seamless seamlessly robust cutting-edge innovative revolutionary world-class trusted reliable
comprehensive impressive excellent outstanding renowned premier perfect effortless effortlessly unique unparalleled unmatched superior secure safe popular famous
award-winning groundbreaking state-of-the-art game-changing remarkable exceptional amazing
provides offers features delivers boasts represents embodies constitutes comprises encompasses leverages leveraging utilises utilizes underlying ecosystem paradigm
exactly really truly genuinely actually obviously notably moreover furthermore empowers empowering`))
