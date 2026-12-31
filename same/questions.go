package same

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The questions. Adding one is an entry here: what to ask, how to draw its input, and where the right
// answer comes from. It earns its place when three tools or more on the list can answer it, and its
// answer is the same whoever is asked. A question of taste ("the best hotel") has no place here.
//
// The lists the inputs come from are public like the rest. What a server can't know is which will be
// drawn, and a number is drawn from thousands.

// Questions is every question, by the order they're asked in.
var Questions = []Question{
	{
		ID: "length", Kind: Number, Near: 0.002, By: 0.006,
		Asks: "How many kilometres is {{value}} miles?", Is: "the number of kilometres",
		Uses: []string{"value"}, Tools: units, Param: regexp.MustCompile(`(?i)value|amount|quantity|number|input|expression`),
		Draw:  func(r *rand.Rand, _ time.Time) Input { return Input{"value": tenths(r, 100, 9000)} },
		Truth: func(in Input, _ time.Time) Value { return Value{Num: num(in["value"]) * 1.609344} },
	},
	{
		ID: "heat", Kind: Number, By: 0.06,
		Asks: "What is {{value}} degrees Fahrenheit in degrees Celsius?", Is: "the temperature in degrees Celsius",
		Uses: []string{"value"}, Tools: units, Param: regexp.MustCompile(`(?i)value|amount|quantity|number|input|expression`),
		Draw:  func(r *rand.Rand, _ time.Time) Input { return Input{"value": tenths(r, -400, 4000)} },
		Truth: func(in Input, _ time.Time) Value { return Value{Num: (num(in["value"]) - 32) * 5 / 9} },
	},
	{
		// banks fix a rate once a day and markets move all day, so this only finds a tool that's plainly out
		ID: "currency", Kind: Number, Near: 0.02,
		Asks: "How many {{to}} is 100 EUR at the latest rate?", Is: "the amount in the other currency for 100 EUR, or the rate for 1 EUR",
		Uses: []string{"to"}, Tools: money, Param: regexp.MustCompile(`(?i)to|currenc|quote|symbol|target|pair`),
		Draw: func(r *rand.Rand, _ time.Time) Input {
			return Input{"to": pick(r, "USD", "GBP", "CHF", "SEK", "NOK", "DKK", "PLN", "CZK", "CAD", "AUD")}
		},
	},
	{
		ID: "currency-past", Kind: Number, Near: 0.005,
		Asks: "How many EUR was 100 GBP at the rate of {{date}}?", Is: "the amount in EUR for 100 GBP, or the rate for 1 GBP",
		Uses: []string{"date"}, Tools: money, Param: regexp.MustCompile(`(?i)date|day|at|as_?of|start`),
		Draw: func(r *rand.Rand, _ time.Time) Input {
			for { // a day the banks were open: a Tuesday to a Thursday, away from the turn of the year
				d := time.Date(2023, 1, 10, 0, 0, 0, 0, time.UTC).AddDate(0, 0, r.IntN(1080))
				if w := d.Weekday(); w >= time.Tuesday && w <= time.Thursday && (d.Month() != time.December || d.Day() < 20) && (d.Month() != time.May && d.Month() != time.January) {
					return Input{"date": d.Format("2006-01-02")}
				}
			}
		},
	},
	{
		ID: "coin", Kind: Number, Near: 0.015,
		Asks: "What is the price of one {{name}} ({{symbol}}) in US dollars now?", Is: "the price in US dollars", Hint: "price usd last",
		Uses:  []string{"symbol|symbol_lower|name|name_lower"},
		Tools: regexp.MustCompile(`(?is)\b(btc|bitcoin|crypto\w*|coins?)\b.{0,120}\b(price|ticker|quote|market data)|\b(price|ticker|quote)s?\b.{0,120}\b(btc|bitcoin|crypto\w*|coins?)\b`),
		Param: regexp.MustCompile(`(?i)symbol|coin|asset|currency|pair|ticker|token|id|query|product|instrument|market`),
		Draw: func(r *rand.Rand, _ time.Time) Input {
			c := strings.Split(pick(r, "BTC Bitcoin", "ETH Ethereum", "SOL Solana", "XRP XRP", "DOGE Dogecoin", "ADA Cardano", "LTC Litecoin"), " ")
			return Input{"symbol": c[0], "symbol_lower": strings.ToLower(c[0]), "name": c[1], "name_lower": strings.ToLower(c[1])}
		},
	},
	{
		ID: "clock", Kind: Clock, By: 3,
		Asks: "What is the time now in {{city}} (time zone {{zone}})?", Is: "the local time there now",
		Uses: []string{"zone|city"}, Tools: regexp.MustCompile(`(?is)\b(current|local)\b.{0,20}\b(date|time|clock)|time now|time in\b|timezone clock|date/time`),
		Param: regexp.MustCompile(`(?i)zone|^tz$|place|city|location|query`),
		Draw: func(r *rand.Rand, _ time.Time) Input {
			c := strings.Split(pick(r, "Tokyo=Asia/Tokyo", "Kathmandu=Asia/Kathmandu", "Sydney=Australia/Sydney", "Bucharest=Europe/Bucharest", "Denver=America/Denver",
				"Nairobi=Africa/Nairobi", "Lima=America/Lima", "Kolkata=Asia/Kolkata", "Halifax=America/Halifax", "Phoenix=America/Phoenix"), "=")
			return Input{"city": c[0], "zone": c[1]}
		},
		Truth: func(in Input, now time.Time) Value {
			z, err := time.LoadLocation(in["zone"])
			if err != nil {
				panic(err) // a zone in the list above that isn't one: the test finds it
			}
			now = now.In(z)
			return Value{Num: float64(now.Hour()*60+now.Minute()) + float64(now.Second())/60}
		},
	},
	{
		ID: "registered", Kind: Day,
		Asks: "On what date was the domain name {{domain}} first registered?", Is: "the date the domain was registered (created), not when it was updated or expires", Hint: "creat regist",
		Uses: []string{"domain"}, Tools: regexp.MustCompile(`(?is)\b(whois|rdap)\b|domain.{0,40}(registration|registered|lookup|age\b|record)`),
		Param: regexp.MustCompile(`(?i)domain|name|query|host|url`),
		Draw: func(r *rand.Rand, _ time.Time) Input {
			return Input{"domain": pick(r, "wikipedia.org", "debian.org", "python.org", "ietf.org", "gnu.org", "apache.org", "archive.org", "eff.org", "mozilla.org",
				"kernel.org", "postgresql.org", "openstreetmap.org", "arxiv.org", "creativecommons.org", "haskell.org", "wikimedia.org", "torproject.org", "letsencrypt.org")}
		},
	},
	{
		ID: "mail", Kind: Holds,
		Asks: "Which mail servers (MX records) does {{domain}} have?", Is: "the names of its mail servers",
		Uses: []string{"domain"}, Tools: regexp.MustCompile(`(?is)\bdns\b.{0,60}(records?|lookup|query)|(lookup|query|look up).{0,40}\bdns\b|\bmx records?\b`),
		Param: regexp.MustCompile(`(?i)domain|name|query|host`),
		Draw: func(r *rand.Rand, _ time.Time) Input {
			return Input{"domain": pick(r, "wikipedia.org", "debian.org", "python.org", "ietf.org", "gnu.org", "archive.org", "kernel.org", "postgresql.org", "arxiv.org", "freebsd.org")}
		},
		Look: func(ctx context.Context, in Input) (Value, error) {
			mx, err := net.DefaultResolver.LookupMX(ctx, in["domain"])
			var v Value
			for _, m := range mx {
				if h := strings.ToLower(strings.TrimSuffix(m.Host, ".")); h != "" {
					v.Words = append(v.Words, []string{h})
				}
			}
			if err == nil && len(v.Words) == 0 {
				err = errors.New("no mail servers")
			}
			return v, err
		},
	},
	{
		ID: "severity", Kind: Number, By: 0.05,
		Asks: "What is the CVSS version 3 base score of {{cve}}?", Is: "the CVSS v3 (3.0 or 3.1) base score, a number from 0 to 10", Hint: "cvss basescore",
		Uses: []string{"cve"}, Tools: cves, Param: regexp.MustCompile(`(?i)cve|id|query|search`),
		Draw: func(r *rand.Rand, _ time.Time) Input { return Input{"cve": pick(r, known...)} },
	},
	{
		ID: "exploited", Kind: Number, By: 0.02,
		Asks: "What is the EPSS score of {{cve}}, the chance it's exploited in the next 30 days?", Is: "the EPSS probability as a share of 1 (0.97, where a percentage says 97), not the percentile", Hint: "epss",
		Uses: []string{"cve"}, Tools: cves, Param: regexp.MustCompile(`(?i)cve|id|query|search`),
		Draw: func(r *rand.Rand, _ time.Time) Input { return Input{"cve": pick(r, known...)} },
	},
	{
		ID: "network", Kind: Number,
		Asks: "Which autonomous system announces the IP address {{ip}}?", Is: "the AS number, without the letters AS", Hint: "asn as",
		Uses: []string{"ip"}, Tools: regexp.MustCompile(`(?is)\basn\b|autonomous system|\bip (address|lookup|info)|geoloc`),
		Param: regexp.MustCompile(`(?i)^ips?$|ip_?addr|address|query|target|indicator`),
		Draw: func(r *rand.Rand, _ time.Time) Input {
			return Input{"ip": pick(r, "8.8.8.8", "1.1.1.1", "9.9.9.9", "193.0.6.139", "208.80.154.224", "140.82.121.4", "151.101.1.69", "208.67.222.222")}
		},
	},
	{
		ID: "holiday", Kind: Day,
		Asks: "On what date is Easter Monday, a public holiday in Germany, in {{year}}?", Is: "the date of Easter Monday", Hint: "easter ostermontag",
		Uses: []string{"year"}, Tools: regexp.MustCompile(`(?i)\bholidays?\b`), Param: regexp.MustCompile(`(?i)year|date|from`),
		Draw: func(r *rand.Rand, now time.Time) Input { return Input{"year": strconv.Itoa(now.Year() + r.IntN(2))} },
		Truth: func(in Input, _ time.Time) Value {
			return Value{Num: days(easter(int(num(in["year"]))).AddDate(0, 0, 1))}
		},
	},
	{
		ID: "page", Kind: Holds,
		Asks: "Read the web page {{url}} and give all of its text.", Is: "the page's whole text",
		Uses: []string{"url"}, Tools: regexp.MustCompile(`(?is)(fetch|read|scrape|extract|convert|get)\b.{0,60}\b(url|web ?pages?|website)\b|\burl to (markdown|text)`),
		Param: regexp.MustCompile(`(?i)^(url|urls|link|links|uri|address|page_url|target_url|website_url)$`),
		Draw:  func(r *rand.Rand, _ time.Time) Input { return Input{"url": pick(r, pages()...)} },
		Truth: func(in Input, _ time.Time) Value { return pageWords(in["url"]) },
	},
	{
		ID: "search", Kind: Holds,
		Asks: "Search the web for: {{query}}", Is: "the results",
		Uses: []string{"query"}, Tools: regexp.MustCompile(`(?is)search.{0,30}\b(web|internet)\b|web search`), Param: regexp.MustCompile(`(?i)^(q|query|queries|search_queries|search|keywords?|objective|text|term)$`),
		Draw: func(r *rand.Rand, _ time.Time) Input {
			n := pick(r, numbered...)
			f := strings.SplitN(n, " ", 2)
			return Input{"query": "RFC " + f[0] + " " + f[1], "rfc": f[0]}
		},
		// the document is on several addresses, all of them the RFC Editor's or the IETF's
		Truth: func(in Input, _ time.Time) Value {
			n := in["rfc"]
			return Value{Words: [][]string{{"rfc-editor.org/rfc/rfc" + n, "rfc-editor.org/info/rfc" + n, "datatracker.ietf.org/doc/html/rfc" + n, "datatracker.ietf.org/doc/rfc" + n,
				"datatracker.ietf.org/doc/rfc" + n, "tools.ietf.org/html/rfc" + n, "ietf.org/rfc/rfc" + n, "ietf.org/archive/id/rfc" + n}}}
		},
	},
}

var (
	units = regexp.MustCompile(`(?is)unit.{0,3}conver|conver\w*\b.{0,60}\bunits?\b|\bmiles?\b.{0,40}\bkilomet|calculator`)
	money = regexp.MustCompile(`(?is)exchange rates?|currenc\w+.{0,40}conver|conver\w+.{0,120}currenc|reference rate|\bforex\b`)
	cves  = regexp.MustCompile(`(?i)\bcves?\b|\bepss\b|vulnerabilit`)
)

// known are vulnerabilities everybody who keeps a list has had for years.
var known = []string{"CVE-2021-44228", "CVE-2014-0160", "CVE-2017-5638", "CVE-2019-0708", "CVE-2021-34527", "CVE-2022-22965", "CVE-2023-4863", "CVE-2024-3094", "CVE-2018-7600", "CVE-2021-26855"}

// numbered are RFCs to search for, by number and title.
var numbered = []string{"2119 key words for use in RFCs to indicate requirement levels", "8259 the JavaScript Object Notation JSON data interchange format", "9110 HTTP semantics",
	"6749 the OAuth 2.0 authorization framework", "7519 JSON Web Token", "5321 Simple Mail Transfer Protocol", "8446 the Transport Layer Security protocol version 1.3", "3339 date and time on the Internet timestamps", "9562 universally unique identifiers"}

// read is the pages that are read, each with a few of its own words from near its end: a tool that got only
// the top of a page, or its description, hasn't read it. They're documents that don't change.
var read = [][2]string{
	{"https://www.rfc-editor.org/rfc/rfc2119.html", "amalgam of definitions"},
	{"https://www.debian.org/social_contract", "examples of licenses that we consider"},
	{"https://semver.org/", "compatible with ECMA Script"},
	{"https://www.w3.org/Provider/Style/URI", "an epithet of approval"},
	{"https://creativecommons.org/publicdomain/zero/1.0/legalcode.en", "disclaims responsibility for clearing rights"},
	{"https://keepachangelog.com/en/1.1.0/", "unmaintained changelogs"},
	{"https://12factor.net/logs", "long-term archival"},
	{"https://www.apache.org/licenses/LICENSE-2.0", "easier identification within"},
	{"https://peps.python.org/pep-0020/", "honking great idea"},
}

func pages() (urls []string) {
	for _, p := range read {
		urls = append(urls, p[0])
	}
	return urls
}

func pageWords(url string) Value {
	for _, p := range read {
		if p[0] == url {
			return Value{Words: [][]string{{p[1]}}}
		}
	}
	return Value{}
}

func pick(r *rand.Rand, from ...string) string { return from[r.IntN(len(from))] }

// tenths is a number with one decimal place, between two given in tenths, and never a whole one: a
// tool that drops the decimal is then out by enough to see.
func tenths(r *rand.Rand, from, to int) string {
	n := from + r.IntN(to-from)
	if n%10 == 0 {
		n++
	}
	return strconv.FormatFloat(float64(n)/10, 'f', 1, 64)
}

func num(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		panic(fmt.Sprintf("an input of ours isn't a number: %q", s))
	}
	return f
}

func days(t time.Time) float64 { return float64(t.Unix() / 86400) }

// easter is Easter Sunday by the Gregorian calendar (Meeus, Jones and Butcher).
func easter(y int) time.Time {
	a, b, c := y%19, y/100, y%100
	d, e := b/4, b%4
	g := (8*b + 13) / 25
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	n := h + l - 7*m + 114
	return time.Date(y, time.Month(n/31), n%31+1, 0, 0, 0, 0, time.UTC)
}

// Find is the question with this id.
func Find(id string) (Question, bool) {
	for _, q := range Questions {
		if q.ID == id {
			return q, true
		}
	}
	return Question{}, false
}
