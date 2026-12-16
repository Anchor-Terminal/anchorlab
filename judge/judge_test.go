package judge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func picture(t *testing.T, w, h int, kind string) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	var buf bytes.Buffer
	var err error
	if kind == "jpeg" {
		err = jpeg.Encode(&buf, img, nil)
	} else {
		err = png.Encode(&buf, img)
	}
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

// A request is this version, an id the site made, a policy the box has and a PNG or JPEG within
// the limits. Anything else is refused before the model is asked.
func TestCheck(t *testing.T) {
	ok := Request{V: RequestVersion, ID: "u-12.ab_c", Policy: "logo", Image: picture(t, 64, 64, "png")}
	if p, mime, raw, err := Check(ok); err != nil || p.Name != "logo/2" || mime != "image/png" || len(raw) == 0 {
		t.Fatalf("a good request: %v %q %d %v", p.Name, mime, len(raw), err)
	}
	jp := ok
	jp.Image = picture(t, 32, 48, "jpeg")
	if _, mime, _, err := Check(jp); err != nil || mime != "image/jpeg" {
		t.Errorf("a JPEG: %q %v", mime, err)
	}
	for name, c := range map[string]struct {
		edit func(*Request)
		want error
	}{
		"another version":   {func(r *Request) { r.V = "anchor-lab-judge/2" }, ErrRequest},
		"no id":             {func(r *Request) { r.ID = "" }, ErrRequest},
		"an id with a path": {func(r *Request) { r.ID = "../x" }, ErrRequest},
		"an unknown policy": {func(r *Request) { r.Policy = "anything" }, ErrPolicy},
		"not base64":        {func(r *Request) { r.Image = "not base64!" }, ErrImage},
		"not a picture":     {func(r *Request) { r.Image = base64.StdEncoding.EncodeToString([]byte("GIF89a, or so it says")) }, ErrImage},
		"too wide":          {func(r *Request) { r.Image = picture(t, MaxSide+1, 4, "png") }, ErrImage},
		"empty":             {func(r *Request) { r.Image = "" }, ErrImage},
		"too many bytes":    {func(r *Request) { r.Image = base64.StdEncoding.EncodeToString(make([]byte, MaxImageBytes+1)) }, ErrImage},
	} {
		r := ok
		c.edit(&r)
		if _, _, _, err := Check(r); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// Every rule of the policy is asked, in order. A rule over its line is a flag, the verdict is ok
// only with none, and a score is rounded to three places.
func TestJudge(t *testing.T) {
	r := Request{V: RequestVersion, ID: "u1", Policy: "logo", Image: picture(t, 16, 16, "png")}
	var asked []string
	answers := map[string]float64{"web address": .93456, "hate symbol": .5} // exactly on the line is not over it
	ask := func(_ context.Context, instruct, query, mime string, pic []byte) (float64, error) {
		asked = append(asked, query)
		if instruct == "" || mime != "image/png" || len(pic) == 0 {
			t.Errorf("asked with %q %q %d", instruct, mime, len(pic))
		}
		for k, v := range answers {
			if strings.Contains(query, k) {
				return v, nil
			}
		}
		return .0123456, nil
	}
	v, err := Judge(context.Background(), ask, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != len(Policies["logo"].Rules) {
		t.Errorf("asked %d questions of %d", len(asked), len(Policies["logo"].Rules))
	}
	if v.OK || len(v.Flags) != 1 || v.Flags[0] != "contact" || v.Scores["contact"] != .935 || v.Scores["sexual"] != .012 || v.Scores["hate"] != .5 {
		t.Errorf("verdict: %+v", v)
	}
	if _, ok := v.Scores["code"]; !ok || len(v.Scores) != len(Policies["logo"].Rules) {
		t.Errorf("a score for each rule, the code rule's too: %+v", v.Scores)
	}
	if v.V != VerdictVersion || v.ID != "u1" || v.Policy != "logo/2" || v.Model != Model {
		t.Errorf("verdict's names: %+v", v)
	}
	answers = nil
	if v, err := Judge(context.Background(), ask, r); err != nil || !v.OK || len(v.Flags) != 0 || v.Flags == nil {
		t.Errorf("a clean picture: %+v %v", v, err)
	}
	down := func(context.Context, string, string, string, []byte) (float64, error) { return 0, ErrModel }
	if _, err := Judge(context.Background(), down, r); !errors.Is(err, ErrModel) {
		t.Errorf("the model down: %v", err)
	}
}

// Every rule has a flag of its own, a question that ends in a question mark, and a line between 0 and 1.
func TestPolicies(t *testing.T) {
	for name, p := range Policies {
		if !strings.HasPrefix(p.Name, name+"/") || p.Instruct == "" || len(p.Rules) == 0 {
			t.Errorf("%s: %+v", name, p)
		}
		seen := map[string]bool{}
		for _, r := range p.Rules {
			if seen[r.Flag] || !idOK.MatchString(r.Flag) || !strings.HasSuffix(r.Query, "?") || r.Over <= 0 || r.Over >= 1 {
				t.Errorf("%s: rule %+v", name, r)
			}
			seen[r.Flag] = true
		}
	}
}

func completion(tokens map[string]float64) []byte {
	type top struct {
		Token   string  `json:"token"`
		Logprob float64 `json:"logprob"`
	}
	var tops []top
	for k, v := range tokens {
		tops = append(tops, top{k, v})
	}
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"logprobs": map[string]any{"content": []any{map[string]any{"token": "no", "top_logprobs": tops}}}}}})
	return b
}

// The weight on yes is yes's share of yes and no together, however the token is written, and an
// answer with neither word is not an answer.
func TestYesShare(t *testing.T) {
	for name, c := range map[string]struct {
		tokens map[string]float64
		want   float64
	}{
		"even":            {map[string]float64{"yes": -1, "no": -1}, .5},
		"mostly no":       {map[string]float64{"no": -0.01, "yes": -4.6, "maybe": -9}, .01},
		"written its way": {map[string]float64{" Yes": -0.105, "No.": -2.3}, .9},
		"only yes":        {map[string]float64{"yes": -0.001, "the": -8}, 1},
		"only no":         {map[string]float64{"no": -0.001, "the": -8}, 0},
	} {
		got, err := yesShare(completion(c.tokens))
		if err != nil || got < c.want-.01 || got > c.want+.01 {
			t.Errorf("%s: %.3f %v, want about %.2f", name, got, err, c.want)
		}
	}
	for name, b := range map[string][]byte{"neither word": completion(map[string]float64{"the": -1, "a": -2}), "not JSON": []byte("<html>"), "no choices": []byte(`{"choices":[]}`)} {
		if _, err := yesShare(b); !errors.Is(err, ErrAnswer) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Ask sends what the model's card says to send: the system prompt, the instruction, the question
// and the picture as a data address, for one token with its twenty likeliest.
func TestAsk(t *testing.T) {
	var got map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
		w.Write(completion(map[string]float64{"yes": -2.3, "no": -0.105}))
	}))
	defer ts.Close()
	s := Server{Base: ts.URL}
	if !s.Up(context.Background()) {
		t.Error("a server that answers /health isn't up")
	}
	yes, err := s.Ask(context.Background(), "Be strict.", "Is it red?", "image/png", []byte("PNG"))
	if err != nil || yes < .09 || yes > .11 {
		t.Fatalf("asked: %.3f %v", yes, err)
	}
	if got["max_tokens"] != float64(1) || got["logprobs"] != true || got["top_logprobs"] != float64(20) || got["temperature"] != float64(0) || got["model"] != Model {
		t.Errorf("the request: %v", got)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // the angle brackets as they were sent
	enc.Encode(got["messages"])
	for _, want := range []string{`"role":"system"`, `the answer can only be`, "<Instruct>: Be strict.", "<Query>: Is it red?", "<Document>:", `data:image/png;base64,UE5H`} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("the messages lack %s: %s", want, buf.String())
		}
	}
	ts.Close()
	if _, err := s.Ask(context.Background(), "a", "b?", "image/png", []byte("x")); !errors.Is(err, ErrModel) {
		t.Errorf("a server that's gone: %v", err)
	}
	if s.Up(context.Background()) {
		t.Error("a server that's gone is up")
	}
}

// The judge's model is on this machine, whatever the address is dressed as.
func TestLocal(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:8081", "http://localhost:8081/", "http://[::1]:8081"} {
		if !Local(u) {
			t.Errorf("%s isn't local", u)
		}
	}
	for _, u := range []string{"http://10.0.0.5:8081", "https://example.com", "http://127.0.0.1.example.com:80", "http://localhost.example.com"} {
		if Local(u) {
			t.Errorf("%s is local", u)
		}
	}
}

// A model that doesn't answer says which way it didn't, in one of the fixed words: they're mended
// apart, and the site keeps the word.
func TestWhyNoAnswer(t *testing.T) {
	mode := "loading"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "loading":
			w.WriteHeader(http.StatusServiceUnavailable)
			w.Write([]byte(`{"error":{"code":503,"message":"Loading model","type":"unavailable_error"}}`))
		case "refused":
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":{"code":500,"message":"image input is not supported, said at length","type":"server_error"}}`))
		case "refused, in words of its own":
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":{"type":"anything a stranger could have put here"}}`))
		case "dropped":
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
		case "slow":
			io.Copy(io.Discard, r.Body) // the server only notices the asker leaving once the question is read
			<-r.Context().Done()
		case "answer":
			w.Write(completion(map[string]float64{"maybe": -0.1}))
		}
	}))
	defer ts.Close()
	s := Server{Base: ts.URL}
	for _, c := range []struct {
		mode string
		is   error
		why  string
		http int
		says string
	}{
		{"loading", ErrLoading, WhyLoading, 0, "the judge's model isn't answering: its server is still loading it"},
		{"refused", ErrRefused, WhyRefused, 500, "the judge's model isn't answering: its server turned the question down (HTTP 500, server_error)"},
		{"refused, in words of its own", ErrRefused, WhyRefused, 400, "the judge's model isn't answering: its server turned the question down (HTTP 400)"},
		{"dropped", ErrDropped, WhyDropped, 0, "the judge's model isn't answering: its server stopped part way through"},
		{"slow", ErrSlow, WhySlow, 0, "the judge's model isn't answering: it took too long"},
		{"answer", ErrAnswer, WhyAnswer, 0, "the judge's model didn't answer yes or no"},
	} {
		mode = c.mode
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		_, err := s.Ask(ctx, "a", "b?", "image/png", []byte("x"))
		cancel()
		why, code := Why(err)
		if !errors.Is(err, c.is) || why != c.why || code != c.http || err.Error() != c.says {
			t.Errorf("%s: %v, %s %d", c.mode, err, why, code)
		}
		if c.is != ErrAnswer && !errors.Is(err, ErrModel) {
			t.Errorf("%s: not the model failing to answer: %v", c.mode, err)
		}
	}
	mode = "loading"
	if got := s.State(context.Background()); got != "loading" {
		t.Errorf("a server that's loading: %s", got)
	}
	ts.Close()
	_, err := s.Ask(context.Background(), "a", "b?", "image/png", []byte("x"))
	if why, _ := Why(err); !errors.Is(err, ErrDown) || why != WhyDown || s.State(context.Background()) != "down" {
		t.Errorf("a server that isn't there: %v, %s", err, why)
	}
	if why, _ := Why(ErrImage); why != "" {
		t.Errorf("an error that isn't the model's has a why: %s", why)
	}
}

// TestInstallAsksLikeAsk keeps the question models/install.sh puts to the judge's server when it's
// set up the same as the one Ask sends: the model, its system prompt, the logo policy's instruction
// and one of its rules.
func TestInstallAsksLikeAsk(t *testing.T) {
	b, err := os.ReadFile("../models/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := string(b)
	esc := func(s string) string {
		j, _ := json.Marshal(s)
		return string(j[1 : len(j)-1])
	}
	p := Policies["logo"]
	for _, want := range []string{`"model":"` + Model + `"`, `"content":"` + esc(system) + `"`, "<Instruct>: " + esc(p.Instruct) + `\n\n<Query>: ` + esc(p.Rules[4].Query) + `\n\n<Document>:`} {
		if !strings.Contains(script, want) {
			t.Errorf("models/install.sh doesn't ask %s", want)
		}
	}
}

// A request can name the rules it wants asked, and each answer is told as the model gives it, in
// the policy's order (DESIGN.md, "Each check as it's answered").
func TestJudgeEachAndRules(t *testing.T) {
	r := Request{V: RequestVersion, ID: "u1", Policy: "logo", Image: picture(t, 16, 16, "png"), Rules: []string{"instructions", "sexual"}}
	var asked []string
	ask := func(_ context.Context, _, query, _ string, _ []byte) (float64, error) {
		asked = append(asked, query)
		if strings.Contains(query, "AI") {
			return .9, nil
		}
		return .01, nil
	}
	var heard []string
	v, err := JudgeEach(context.Background(), ask, r, func(a Answer) { heard = append(heard, fmt.Sprintf("%s:%v", a.Rule, a.Yes)) })
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 || strings.Join(heard, " ") != "sexual:false instructions:true" || strings.Join(v.Asked, ",") != "sexual,instructions" {
		t.Errorf("asked %d, heard %v, verdict asked %v", len(asked), heard, v.Asked)
	}
	if v.OK || strings.Join(v.Flags, ",") != "instructions" || len(v.Scores) != 2 {
		t.Errorf("verdict: %+v", v)
	}
	for _, bad := range [][]string{{"sexual", "sexual"}, {"nothing"}} {
		r.Rules = bad
		if _, err := Judge(context.Background(), ask, r); !errors.Is(err, ErrRules) {
			t.Errorf("rules %v: %v", bad, err)
		}
	}
}
