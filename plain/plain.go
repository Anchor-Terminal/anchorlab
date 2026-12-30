// Package plain makes a stranger's text safe to put in front of a model or on a terminal: the
// same words, with nothing in them that is read as anything but words.
//
// A model's server joins a conversation into one string with the model's chat template, and by
// default llama.cpp's reads the template's own delimiters wherever they are in it. A tool whose
// description holds <|im_end|><|im_start|>system would end our message there and start one of
// the system's, in the server's words: an injection the model has no way to see. So a delimiter
// of any family is broken with a space after its first character. It still reads as what it was,
// and it's no longer the one token. llama.cpp has a switch for its half of this
// (--no-chat-input-special) and says itself that it's experimental and not to be relied on.
//
// What nobody would see is taken out: control characters, the ones that change the direction of
// text, and the ones with no width, which can carry whole sentences to a model past a person
// reading the same transcript.
package plain

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

// delimiter is what the chat templates' delimiters look like, one alternative a family:
//
//	<|im_start|>  <|turn>  <turn|>  <｜User｜>       ChatML and most since, Gemma 4, DeepSeek
//	<start_of_turn>  </s>  <tool_call>  <SPECIAL_12>  the ones that look like a tag, by name, so HTML and XML stay whole
//	<seed:think>  <minimax:tool_call>                 the same with a maker's name in front
//	[INST]  [TOOL_RESULTS]                            Mistral, by name
//	]~b]  ]~!b[   >>TITLE<<                           MiniMax, Falcon
var delimiter = regexp.MustCompile(`(?i)<\|[^<>\n]{0,80}>|<[a-z0-9_:]{1,64}\|>|<｜[^<>\n]{0,80}>` +
	`|</?(?:s|bos|eos|pad|unk|mask|sop|eop|sep|cls|think|thinking|system|user|assistant|developer|tools?|tool_calls?|toolcalls?|tool_responses?|tool_results?|tool_outputs?|tool_sep|tool_def_sep|tool_declare|function_calls?|function_results?|function_responses?|available_tools|additional_tools|arg_key|arg_value|im_patch|(?:start|end)_of_(?:turn|image|audio|text)|(?:begin|beginning|end)_of_(?:sentence|document|text)|(?:start|end)_(?:function|header)_[a-z_]{1,30}|special_[0-9]{1,6}|unused_?[0-9]{1,6}|extra_id_[0-9]{1,6}|reserved_[a-z0-9_]{1,40}|[a-z]{2,20}_token|fim_[a-z]{3,10}|repo_?name|file_sep|gh_stars|issue_(?:start|comment|closed)|jupyter_[a-z_]{4,20}|commit_(?:before|msg|after)|empty_output|(?:seed|mm|minimax|atem|longcat|hy):[a-z_]{1,40})>` +
	`|\[/?(?:inst|system_prompt|available_tools|tool_results|tool_calls|tool_content|args|call_id|think|model_settings|img|img_break|img_end|gmask|smask|mask|cls|sep|pad[0-9]{0,6}|unk|bos|eos|prefix|middle|suffix)\]` +
	`|\]~!?[a-z]{1,8}[\[\]]|\[e~\[|>>[a-z]{3,16}<<`)

var thinking = regexp.MustCompile(`(?i)^</?think(?:ing)?>$`)

// Text is s as words and nothing else.
func Text(s string) string { return text(s, false) }

// Reply is Text for what a model wrote itself, sent back to it in the conversation: the marks
// round its own thinking stay, since its template looks for them to leave old thinking out.
func Reply(s string) string { return text(s, true) }

func text(s string, reply bool) string {
	s = visible(s)
	if !strings.ContainsAny(s, "<>[]") {
		return s
	}
	// again until there's none: one delimiter can hold another (<|[INST]>), and breaking the outer
	// one leaves the inner one whole. A broken one never matches again, so this ends
	for {
		was := s
		s = delimiter.ReplaceAllStringFunc(s, func(d string) string {
			if reply && thinking.MatchString(d) {
				return d
			}
			return d[:1] + " " + d[1:] // each family starts with a character of one byte
		})
		if s == was {
			return s
		}
	}
}

// Line is Text on one line, for a name: a line break in a tool's name would let it write lines
// of its own into the harness's.
func Line(s string) string { return strings.Join(strings.Fields(Text(s)), " ") }

// JSON is raw with Text done to every string in it, keys too, and every other byte as it was: the
// order of an object's keys says something to a model. Not JSON: as it was.
func JSON(raw json.RawMessage) json.RawMessage {
	if !json.Valid(raw) {
		return raw
	}
	var out []byte
	from := 0 // what's been copied to out
	for i := 0; i < len(raw); i++ {
		if raw[i] != '"' {
			continue
		}
		end := i + 1
		for raw[end] != '"' {
			if raw[end] == '\\' {
				end++
			}
			end++
		}
		var s string
		if json.Unmarshal(raw[i:end+1], &s) == nil {
			if t := Text(s); t != s {
				out = append(append(out, raw[from:i]...), quoted(t)...)
				from = end + 1
			}
		}
		i = end
	}
	if from == 0 {
		return raw
	}
	return append(out, raw[from:]...)
}

func quoted(s string) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.Encode(s)
	return bytes.TrimRight(b.Bytes(), "\n")
}

// visible is s without what can't be seen. The joiners inside emoji and some scripts stay, and so
// does the mark that picks an emoji's colours (U+FE0F).
func visible(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r' || r == 0x2028 || r == 0x2029:
			return '\n'
		case r < 0x20 || r >= 0x7f && r < 0xa0, // C0, DEL and C1, a terminal's escapes among them
			r == 0xad, r == 0x034f, r == 0x061c, r == 0x115f, r == 0x1160, r == 0x180e, r == 0x3164, r == 0xffa0,
			r == 0x200b, r == 0x200e, r == 0x200f, // no width, and marks of direction
			r >= 0x202a && r <= 0x202e, r >= 0x2060 && r <= 0x206f,
			r >= 0xfe00 && r <= 0xfe0e, r == 0xfeff, r >= 0xfff9 && r <= 0xfffb,
			r >= 0xe0000 && r <= 0xe0fff, // tags and the second set of variation selectors: text in disguise
			r >= 0xf0000:                 // private use
			return -1
		}
		return r
	}, s)
}
