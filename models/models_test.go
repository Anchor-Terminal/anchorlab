package models

import (
	"os"
	"strings"
	"testing"
)

// Every model in models.txt has a size, and a model in several files is the sum of them.
func TestSizes(t *testing.T) {
	s := Sizes()
	if s["qwen3.8-27b"] != 28595763840 {
		t.Errorf("qwen3.8-27b: %d", s["qwen3.8-27b"])
	}
	if s["qwen3.5-122b-a10b"] != 40007829376+34200410816 {
		t.Errorf("qwen3.5-122b-a10b, two files: %d", s["qwen3.5-122b-a10b"])
	}
	// a variant counts every file it loads, the one it shares with its model too
	if s["qwen3.8-27b+mtp"] != 28595763840+3164006976 || s["qwen3.8-27b+t0.6"] != s["qwen3.8-27b"] {
		t.Errorf("variants: mtp %d, t0.6 %d", s["qwen3.8-27b+mtp"], s["qwen3.8-27b+t0.6"])
	}
	if len(s) < 20 {
		t.Errorf("only %d models", len(s))
	}
	for m, n := range s {
		if n < 1<<20 {
			t.Errorf("%s: %d bytes", m, n)
		}
	}
}

// A preset's name is what llama-server serves the model as, so none has a colon: llama-server reads
// the part after one as a quant tag and rewrites it (qwen3.8-27b:t0.6 came out as qwen3.8-27b:6).
// Every model in models.txt has a preset of the same name, apart from the judge.
func TestPresetNames(t *testing.T) {
	b, err := os.ReadFile("presets.ini")
	if err != nil {
		t.Fatal(err)
	}
	sections := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := line[1 : len(line)-1]
			if strings.Contains(name, ":") {
				t.Errorf("preset %q: a colon, which llama-server rewrites", name)
			}
			if sections[name] {
				t.Errorf("preset %q twice", name)
			}
			sections[name] = true
		}
	}
	if len(Decide()) == 0 || IsDecide(Judge) || IsDecide("") {
		t.Error("no decision models in models.txt, or one that isn't")
	}
	for _, m := range Decide() {
		// the preset names the file models.txt has the hash of
		if !IsDecide(m) || File(m) == "" || !strings.Contains(string(b), "["+m+"]\nmodel = @MODELS@/"+Path(m)+"\nc = 32768\n") {
			t.Errorf("%s, a decision model: path %q, hash %q, or a preset that doesn't load that file", m, Path(m), File(m))
		}
	}
	for _, m := range Decide() {
		// and it has a second one, the same but for the processor
		one, two := section(string(b), m), section(string(b), m+OnCPU)
		if two != one+"ngl = 0\ndevice = none\nt = 8\n" || one == "" {
			t.Errorf("%s on the processor isn't its preset with nothing on the GPU:\n%s", m, two)
		}
		if a, on := DecideOn(m); a != m || on != "gpu" {
			t.Errorf("%s: %s on %s", m, a, on)
		}
		if a, on := DecideOn(m + OnCPU); a != m || on != "cpu" || !IsDecide(m+OnCPU) {
			t.Errorf("%s%s: %s on %s", m, OnCPU, a, on)
		}
	}
	if IsDecide(OnCPU) || IsDecide("qwen3.8-27b"+OnCPU) {
		t.Error("a name with +cpu that isn't a decision model's was taken for one")
	}
	for m := range Sizes() {
		if !sections[m] && m != Judge {
			t.Errorf("%s is in models.txt with no preset", m)
		}
	}
	if sections[Judge] {
		t.Errorf("%s has a preset: the router would serve it, and an evaluation could be started on it", Judge)
	}
	if Sizes()[Judge] == 0 || File(Judge) == "" {
		t.Errorf("%s isn't in models.txt with its size and hash", Judge)
	}
}

// A model's preset sampling reads as /props names it, and its file's hash is the first in the list.
func TestSamplingAndFile(t *testing.T) {
	s, ok := Sampling("muse-glimmer-30b")
	if !ok || s["temperature"] != 1.0 || s["top_p"] != 0.95 || s["top_k"] != 64 || len(s) != 3 {
		t.Errorf("muse-glimmer-30b: %v %v", s, ok)
	}
	if s, ok := Sampling("lfm3-1.7b"); !ok || s["repeat_penalty"] != 1.1 || s["temperature"] != 0.1 {
		t.Errorf("lfm3-1.7b: %v", s)
	}
	if _, ok := Sampling("no-such-model"); ok {
		t.Error("a model with no section")
	}
	if f := File("qwen3.5-122b-a10b"); f != "690a72066b02b108ac46e196f5359beb20214da31b1d647549e73163b2106658" {
		t.Errorf("file: %s", f)
	}
}

// section is a preset's lines, up to the blank one or comment after it.
func section(ini, name string) string {
	_, rest, _ := strings.Cut(ini, "\n["+name+"]\n")
	out := ""
	for _, l := range strings.Split(rest, "\n") {
		if l == "" || strings.HasPrefix(l, ";") || strings.HasPrefix(l, "[") {
			break
		}
		out += l + "\n"
	}
	return out
}
