package answer

import (
	"encoding/json"
	"testing"
)

// The refusals are shapes servers on the list really answered with on 31 December 2026, cut down and
// with nobody's name in them. The answers are real ones that have the same words in them.
func TestRead(t *testing.T) {
	for _, c := range []struct {
		why, text string
		want      Kind
	}{
		{"a 402 written in the body", `{"url":"https://api.example/price/btc","status":402,"payment_required":true,"price_atomic":"2000","payTo":"8iZb","how_to_pay":["Run: pay"]}`, Pay},
		{"x402's own body", `{"x402Version":1,"error":"X-PAYMENT header is required","accepts":[{"scheme":"exact","payTo":"0x1"}]}`, Pay},
		{"how to pay instead of an answer", `{"tool":"page","paid":{"priceUsd":"$0.015","accepts":{"base":{"payTo":"0x1"}}},"inputSchema":{"type":"object"}}`, Pay},
		{"in words", `Payment required: this tool costs $0.01 a call.`, Pay},
		{"no key, by a code", `{"error":"not_authenticated","message":"No credentials configured.","action_required":"Add credentials when configuring the MCP server.","example":"mcp add"}`, Key},
		{"no key, in a sentence", `{"error":"API key is required for this tool. Pass it via header 'Authorization: Bearer <key>'."}`, Key},
		{"a key that's wrong", `{"error":"Search failed","detail":"Invalid Example API key: the value does not start with 'ex-'.","documentation":"https://docs.example"}`, Key},
		{"a tool that needs one", `{"error":"list_sites requires an API key. Send it as x-api-key.","success":false}`, Key},
		{"in a line", `Error: missing API key. Set EXAMPLE_KEY.`, Key},
		{"an argument that's missing", `{"ok":false,"error":"missing_params","hint":"provide ?task=code or ?model=<id>"}`, Failed},
		{"an error in a list", `{"error":["EGeneral:Invalid arguments"]}`, Failed},
		{"two wrappers down", `{"code":200,"data":{"success":true,"data":{"error":{"status":503,"body":{"code":50301}}}},"message":"ok"}`, Failed},
		{"a line that starts with it", `Error executing tool read_page: field required`, Failed},

		{"no error, as an empty list", `{"error":[],"result":{"status":"online"}}`, Real},
		{"no error, as null", `{"error":null,"query":"x","results":[]}`, Real},
		{"a price list for paid tools", `{"protocol":"x402 v2","network":"eip155:8453","payTo":"0x5","howToPay":"Call a paid tool without payment to receive PaymentRequired","tools":[{"name":"a","price":"$0.01"}]}`, Real},
		{"services that take payment", `{"items":[{"accepts":[{"payTo":"0xa","amount":"2000"}]}],"x402Version":1}`, Real},
		{"one such service", `{"name":"Oracle","url":"https://x.example","x402Version":2,"accepts":[{"payTo":"0xa"}]}`, Real},
		{"what a sign-in tool found", `{"status":"not_authenticated","next_step":"Use Connect to sign in."}`, Real},
		{"a site that's down, which was the question", `{"url":"https://down.example","error":"connect ECONNREFUSED","checked_at":"2026-12-31T03:00:00Z"}`, Real},
		{"a check that found something wrong", `{"valid":false,"ok":false,"record":"v=spf1","message":"no all mechanism"}`, Real},
		{"an error beside the rest of an answer", `{"error":"one source timed out","results":[{"price":3}]}`, Real},
		{"docs about keys", "# Get a key\n\nEvery call needs an API key. A missing API key gets HTTP 401.\n\n## Steps\n\n1. Sign in\n2. Make one\n", Real},
		{"a sentence about errors", `Error budgets were met in every region last week, and no incident was opened.`, Real},
		{"a tool with little to say", `ok`, Real},
		{"nothing", ``, Real},
	} {
		if got := Read(c.text, nil); got != c.want {
			t.Errorf("%s: %q, want %q", c.why, got, c.want)
		}
	}
	// structured content on its own, with a line beside it that doesn't say
	if got := Read("Done.", json.RawMessage(`{"success":false,"error":"unauthorized"}`)); got != Key {
		t.Errorf("a refusal in the structured content is %q", got)
	}
}
