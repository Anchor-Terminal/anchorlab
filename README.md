# anchorlab

The harness [Anchor Terminal](https://www.anchorterminal.com) uses to try the tools it lists. It
runs on a box of our own, has a local model write small Go programs that call a hosted MCP server's
tools, runs each program in a sandbox with no network, and writes down what happened: which tools
answered, on which attempt, how fast, and what it cost.

It's public so that anyone can see exactly how a tool is tested, and a vendor can run the same thing
against their own server and check our numbers. `DESIGN.md` has why it's built this way. This file
is how to build it, install it and run it.

It's early. The tests pass and the systemd units pass `systemd-analyze verify`, but the units
haven't had their first run on real hardware yet. The tasks so far are `connect` (open the server
and list its tools) and `explore` (can a model, given only what the server says about its tools,
get each one to answer?). Hosted MCP servers only: the ones that need no key, and the ones we've
been given a key for (Keys, below).

Go, standard library only. MIT licence.

The clients for [letme](https://letme.dev), which picks a tool for a job, are here too:
[clients/letme](clients/letme).

## What it runs on, and why

One machine for now: a Minisforum MS-S1 Max, with an AMD Ryzen AI Max+ 395 (Strix Halo), 128 GB of
unified memory with about 100 GB of it given to the GPU, and 4 TB of disk, on Debian 13. It sits
beside the server that runs anchorterminal.com, on the same switch. It can reach the internet and
nothing else on the local network, and the only way in is from that server. The models run on it
with llama.cpp over Vulkan, one at a time; `MODELS.md` has which ones and how.

Why this machine: what decides which models a machine can run is how much memory its GPU can use,
and unified memory lets the GPU use most of the machine's. This was the cheapest machine with
128 GB of unified memory we could find, cheaper than any other unified-memory machine of that size
for running models locally. The trade is speed. Its memory bandwidth is 256 GB/s, so a dense model
reads all of itself for every token and is slow, and the mixture-of-experts models, which read only
their active part, are the ones that run well.

We plan to add machines as the lab earns its keep. The harness doesn't need changing for that: each
box runs its own copy, tests its own list and is collected the same way.

```
go test -short ./...   # a few seconds
go test ./...          # also compiles and runs real programs in the cell's code
```

## How a test runs

1. The harness opens the server under test and lists its tools. A tool the server marks
   destructive, or marks as not read-only, is never called. For a server that doesn't say, a tool
   named like a change (`create_`, `delete_`, `send_`, `submit_`, `pay_` and the rest in
   `gateway/gateway.go`) isn't either. Anchor Terminal's own `/mcp` marks all 23 of its tools: the
   lab would call the 13 read-only ones and leave the 10 that post, file, send or edit.
2. The model reads the tool list and replies with a Go program. The program can do one thing to
   the outside world: `tool.Call(name, args)`, which goes down a pipe to the harness. A list too
   long for one message (over 40 tools, or 60,000 characters of descriptions and schemas) is
   described a batch at a time, the tools the lab will call only, and a tool is called once it has
   been described.
3. The program is built and run in a cell: a systemd unit started for that one job, as a user made
   for it, with no network at all (not even loopback), the system read-only, and limits on memory,
   processes and time. The harness can't pass the cell an option, so a harness that's been talked
   into something can't weaken one.
4. The harness's gateway makes each call the program asks for, to the server under test and
   nowhere else (https, a public address off the box's own network checked at connect time, no redirects, no proxy, no
   credentials from the model), and counts and times it. A tool that changes something is called only when it declares a dry run
   (`"_meta": {"anchorterminal.com/dryRun": true}` and a boolean `dryRun` argument), and then always
   with `dryRun: true`, set by the gateway. A server that answers two calls with 401
   or 403 and nothing else gets no more calls that run: it wants a key, which the lab doesn't have,
   and its result says so (`auth`) rather than counting against the model. A call whose arguments
   don't fit the tool's own input schema is held back, and the program is told which arguments and
   why. That's the model's mistake, so it isn't a try and isn't an error on the server's record.
   It happens twice a tool at most, and never after the server has turned a call to that tool
   down in its own words.
5. What the program printed goes back to the model, up to 12 replies, and more for a server
   described in batches. Whatever was cut for its size on the way, a tool's answer or the
   program's output, says how much there was. The outcome is arithmetic over the gateway's
   counts, never the model's opinion.

Everything is written down as it happens. Only numbers and words from fixed lists leave the box: no
tool description, no error message and nothing a model wrote, apart from the paragraphs about listings
("What a listing is", below), which it writes without seeing either. The transcripts stay on the box for a
person to read.

What a server sends is a stranger's text all the way through. It reaches the model as plain words:
the marks a model's chat template uses to tell one speaker from another are broken wherever they're
found in it, and characters nobody can see are taken out (`plain/`). A tool can still ask the model
for something in ordinary words, and what that can do is limited by the rest of this list. To
report a hole in any of it, see [SECURITY.md](SECURITY.md).

## What runs where

| Where | What | As |
| --- | --- | --- |
| The lab box | `anchor-lab run`, the harness (`anchor-lab.service`) | `anchorlab`, a user with no shell |
| The lab box | `anchor-lab cell`, one for each program (`anchor-lab-cell@.service`, started by the socket) | a user made for that run, no network |
| The lab box | `anchor-lab pen`, one for each server that runs on its user's own machine (`anchor-lab-pen@.service`, started by the socket) | a user made for that run, no network |
| The lab box | `anchor-lab sync`, when the collecting server asks over SSH, on a box installed with `-labsync` | `labsync`, by SSH key, this one command |
| The lab box | `anchor-lab stats`, numbers for an admin page (`anchor-lab-stats.service`) | a user made each start, read-only |
| The lab box | `llama-server` with the judge's model (`llama-judge.service`), asked by the stats service about a picture | `llama`, this machine only, no GPU |
| Anywhere | `build.sh`; `anchor-lab targets`, the list of servers to test, from Anchor Terminal's public API | anyone |

The box needs Debian or another systemd distribution, Go (the cells compile the programs with it),
Python and git for the pens (`apt install python3 git`),
and a model served on the box itself in the OpenAI chat format. The harness refuses a model address
that isn't the box: the prompts hold strangers' text. `MODELS.md` sets that up with llama.cpp: the
GPU, the build, 30 models, and one `llama-server` that loads whichever the harness asks for.

## Deploying

On the box, as yourself (not root), from a clone of this repository, the first time and every time
after:

```
git clone https://github.com/Anchor-Terminal/anchorlab && cd anchorlab   # the first time
./deploy.sh                                                               # every time
```

It pulls, then compares what the lab is made of with the last deploy that worked. When only notes or
tests changed, or nothing did, it installs nothing and the lab works on through it. When only the
model server's installer or units changed, that's all it installs. Otherwise it asks for your password once, for sudo, and
then runs to the end with nothing to answer: it builds and runs the short tests, downloads the model the lab uses and the judge's if any of
their files is missing, pauses the lab, installs the model server's presets and the lab (`models/install.sh`,
`install.sh`, the only two things it runs as root), takes a fresh list of servers to test from
Anchor Terminal, and lifts the pause. The lab then carries on where it was: an evaluation from its
checkpoint, a retest with the servers it hadn't reached, a bench from its start. llama-server is
restarted only when its presets or its unit changed, so its model stays loaded otherwise.

Each line has the date and time, each step says how long it usually takes and, on a terminal, how
long it's been going, and it ends with what every step took.

| | |
| --- | --- |
| `./deploy.sh -plan` | what a deploy of the files here would do, doing nothing |
| `./deploy.sh -full` | everything, whatever changed |
| `./deploy.sh -log` | the last ten deploys, with the commits each brought |
| `./deploy.sh -times` | how long each step usually takes |

A pull, a build or an install that fails stops it there, and up to the installs the running lab
hasn't been touched. A model that doesn't download, or a list that doesn't come, is said and
passed over. A lab you paused yourself stays paused. `./deploy.sh -no-pull` installs what's checked
out, and `./deploy.sh -llama` also pulls and rebuilds llama.cpp in the checkout `LLAMA_CPP` names in
`private/settings.env` (MODELS.md, "llama.cpp").

What it can't do for you, once: llama.cpp built the first time and the models folder made
(MODELS.md), the model the lab uses (`anchor-lab model use <name>`), and the lines install.sh
prints for the site's server, its key and the firewall (Putting it on the box, below).

## Building

`deploy.sh` builds, and `./build.sh` alone builds without installing anything. The repository is
public, so the clone needs no key, and the box has Go for the cells anyway:

```
./build.sh                          # with the public sample bench set
./build.sh path/to/private.go.txt   # with a bench set of your own (see "Picking the model")
```

It vets, runs the short tests and writes `./anchor-lab`. A private bench set is one file, copied
into `private/` on the box and named in `private/settings.env`, so `./build.sh` alone picks it up.
Building elsewhere and copying the binary over works too.

## The list of servers to test

The lab tests the tools Anchor Terminal lists, and takes the list from Anchor Terminal's public
API, the same `/api/v1/tools.json`, followed page by page to the last, and `/api/v1/indexed.json`
anyone can read. In this order:

1. Every reviewed listing whose hosted MCP server answered the site's own probe without a key (111
   on 17 November 2026, 147 on 7 December).
2. Every reviewed plain HTTP API with an OpenAPI document and `auth` none or mixed (318 on 7
   December). Mixed means some of it needs no key, so many of these answer most requests with a
   401, which the result records as `auth`.
3. Every MCP server in the site's index, built from public catalogues and not reviewed, whose hosted
   address answered the probe without a key, leaving out one that duplicates a reviewed listing (511
   on 7 December).

The MCP servers list their tools without an account; some then want a key to run them, and a key
we're given for one is sealed to the box (Keys, below).

```
./anchor-lab targets > targets.json                   # from https://www.anchorterminal.com/api/v1/tools.json, page by page, and indexed.json
./anchor-lab targets -index indexed.json > targets.json  # with a copy of the index saved earlier
./anchor-lab targets -index "" > targets.json         # the reviewed listings only
```

It needs nothing but the internet, so it can run on the box itself. `targets.json`:

```json
{"v": "anchor-lab-targets/1", "made": "2026-11-17T00:00:00Z",
 "targets": [{"slug": "anchor-terminal", "name": "Anchor Terminal", "company": "anchorterminal.com",
              "url": "https://www.anchorterminal.com/mcp/connected"}]}
```

`company` is the company's id as the site has it, which decides where the lab files what it finds
(below). For your own server, write a list by hand. The example is us: Anchor Terminal's read-only
MCP server, which needs no key and has seven tools, all marked read-only.

## Putting it on the box

`deploy.sh` runs this. By hand, from the clone, after `./build.sh`: `sudo bash install.sh`. It makes
the `anchorlab` user, installs the binary and the units, and installs nothing else. It adds you, the user who ran
it, to the `anchorlab` group, and to `systemd-journal` so `journalctl` shows the lab's logs: log in
again, and everything after this needs no sudo. It can be run
again: it replaces the binary and the units and leaves the state alone. It prints what's left:

1. A model: `anchor-lab model use <name>` (the names in `MODELS.md`). The harness speaks to
   `http://127.0.0.1:8080/v1` unless `ANCHOR_LAB_MODEL_URL` in `/etc/anchor-lab/env` says another
   address on the same machine. It sends no temperature, so the server's setting for each model
   applies, unless `ANCHOR_LAB_TEMPERATURE` sets one for all. It asks the server what
   context each model was loaded with and uses up to 131,072 tokens of it, unless
   `ANCHOR_LAB_CONTEXT` sets another ceiling, and cuts a long conversation to fit. With no model, only `connect` runs, which is a fine first day.
2. The first list: `anchor-lab targets -inbox /var/lib/anchor-lab`.
3. For a server to collect results over SSH: `sudo bash install.sh -labsync` makes the `labsync` user, then its public key in `/var/lib/labsync/.ssh/authorized_keys`, on
   one line that starts `restrict,command="/usr/local/bin/anchor-lab sync" `, and `labsync` added
   to sshd's `AllowUsers`, key only.

## The first run

The harness starts testing as soon as it has a list. Watch it:

```
anchor-lab status -watch
tail -f /var/lib/anchor-lab/events/$(date -u +%F).ndjson
```

If a cell can't build or run, the event says why, and `journalctl -u 'anchor-lab-cell@*'` has the
cell's own words. The unit's system call filter is the first suspect: a refused call shows as
"operation not permitted" in the build output.

## No sudo

Installing is root's work: `sudo bash install.sh` and `sudo bash models/install.sh`, once and again
after an update, which `./deploy.sh` runs for you and asks sudo for nothing else. Running the lab isn't. Everything else here works as an ordinary user in the
`anchorlab` group, which the installer puts you in: reading the state (`status`, the events, the
research), switching the model, making the list and asking for a bench. Those go through the
lab's inbox (`/var/lib/anchor-lab/inbox`), the one folder the group may write, and the harness acts
on them as its own user. Nothing in this README asks for sudo after the install.

## Talking to the lab

`anchor-lab status` is the lab from a terminal: what it's testing now (for an evaluation, which
question of which pass, how many right so far and when it should end), what's waiting in the inbox,
today's counts, the machine, and the latest results. The admin page's Lab tab shows the same.

```
anchor-lab status                                 # on the box: reads the state itself
anchor-lab status -from http://<the box>:8790     # from the machine the box lets ask (the stats below)
anchor-lab status -watch                          # again every 10 seconds, until Ctrl-C
anchor-lab pause                                  # stop the model's work for 8 hours, within 5 seconds (-for 2h for another length, up to 24h); the daily round goes on
anchor-lab pause -off                             # go on now
anchor-lab skip -model granite-4.2-30b            # stop its evaluation or bench within 5 seconds, drop what's waiting for it, move on
anchor-lab eval -model granite-4.2-30b -force     # evaluate a model the lab found too slow (over 10 minutes a question)
anchor-lab status -json                           # the stats as they are, for a script
anchor-lab retest -failed                         # test again what failed (Testing again, below)
```

```
anchor-lab 2026.11.17-1400 · model gpt-oss-120b · 61 targets · last event 40 s ago

now      anchor-terminal, exploring, turn 2, 4 calls (1 error), started 3 min ago
today    19 servers (16 opened, 3 didn't) · 15 explored: 6 every tool, 7 some, 2 none
         142 calls (21 errors) · 50 programs (7 didn't build) · model 41 min, 445,000 tokens
machine  load 3.42 2.91 2.10 · memory 39 GB of 124 GB free · GPU 91% 64°C 118W, GTT 67 GB of 100 GB
         / 82 GB of 98 GB free · /var 467 GB of 492 GB free · up 5.1 h

latest (38 kept on the box)
  ended             listing          task                    status  outcome  tools      calls      p50/p95
  2026-11-17 13:07  anchor-terminal  explore · gpt-oss-120b  ok      partial  5/6 of 7   11 (3 err) 240/900 ms
```

`ANCHOR_LAB_STATS_URL` set to the box's address saves typing `-from` each time. `tail -f` on
today's events file is the raw view of the same thing.

## Keys

Some servers list their tools to anyone and run them for no one without an account. Their result
says `auth`, and the site's admin page lists them with what to ask for. A key we're given never
sits anywhere it can be read but this box:

- `install.sh` makes the box a key pair once (`anchor-lab boxkey`). The private half is
  `/etc/anchor-lab/box.key`, root's alone, which systemd hands to the harness's service and nothing
  else (`LoadCredential`). The public half is `/etc/anchor-lab/box.pub`, and the stats give it out.
- The admin page fetches the public half and the admin's browser seals the key and how it's sent
  (a header, a query parameter, or an OAuth client's id and secret) to it, bound to the listing and
  its server's address (`seal/`). The site keeps only the sealed copy and the last four characters.
- The site sends the sealed copy to the box as a signed command, and it waits in
  `inbox/keys/<slug>.json`. The service that takes commands can't open it. The harness opens it
  when it tests that listing, and the gateway sends it to that one server and nowhere else. The
  model and the program never see it, and if the server sends it back it's blanked out first.

A result made with a key says so (`"key": true`).

## Commands from the site

The site's admin page drives the lab with signed commands to `POST /v1/command` on the stats
service: store or delete a sealed key, test servers again (some, the failures, or all) with a
model, bench or evaluate a model, switch the model. Each is HMAC-SHA256 over the version, the time and the
body, with the secret in `/etc/anchor-lab/control.secret` (made by `install.sh`, root's alone,
handed to the stats service by systemd). The site needs the same secret as
`ANCHOR_LAB_CONTROL_SECRET`. A command more than a minute old, or sent twice, is refused, and each
one only writes a file in the inbox, which the harness acts on as itself. Without the secret,
commands are off and the stats answer as before.

With the secret set, the box signs its answers too (the stats, the results, a transcript), so the
site knows they came from the box: the stats carry the box's public key, which keys are sealed to.

`GET /v1/run?id=<run>`, signed the same way, answers with a run's transcript: the tool list, each
program, what it printed, the model's replies and the events. The site shows it to an admin and
keeps none of it.

`GET /v1/evals`, signed the same way, answers with each model's latest evaluation score
(`anchor-lab-evals/1`, `stats/evals.go`): numbers, the model's name and the set's own task ids.
`GET /v1/evals/hard` answers the same way with the hard set's scores.

## The same question to every tool

Tools that do the same job should give the same answer, and the lab checks. A question such as "how many
kilometres is 26.2 miles?" goes to every tool on the list that can take it, at the same moment, and the harness
says which were right (package `same`):

```
anchor-lab same              # every question, and how often each tool was right over the last 30 days
anchor-lab same -q currency  # one, with what each said in its latest round
```

The right answer is worked out by the harness, looked up by it, or what three tools or more from separate
companies agree on. Never a model's opinion. The model's part is a recipe for each tool, made once: how to call it, and
where in what it answers to look. After that a round is calls and arithmetic, every six hours.

**Adding a question** is an entry in `same/questions.go`: what to ask, how to draw its input, and where its right
answer comes from. It needs three tools or more on the list that can answer it, an answer that's the same
whoever is asked, and inputs drawn afresh each round, since anybody can read the file. `go test ./same` checks it's
whole.

`-same=false` on `anchor-lab run` turns it off.

## Servers that run on your own machine

Most MCP servers have no address. They're a package from npm or PyPI that runs on the computer of whoever uses
it, beside their files and keys. The lab runs each one the site lists in a pen (packages `local`, `pen` and
`pkgs`): a copy of its own, with no network, a user made for the run, and a made-up home folder. Then it calls its
tools, the ones that write and delete included, since there's nothing real to harm.

```
anchor-lab local               # whether the pens' walls stand, and every server's latest test
anchor-lab local -slug <slug>  # one: how each start went, what it printed, what it looked up, and its recipe
```

How a server is started and what to ask of it is in its README, in words. The lab's model reads that and works it
out once: the command, its arguments and settings, then up to 8 calls and what a right answer to each has in
it. When a start fails it reads the error and tries again. What it arrives at is kept as a recipe, and the test
goes by the recipe with no model, on every new version of the package and once a week.

A result says whether it started, how long that took, the memory it used, how many packages it brings, how
its calls went, which of the made-up keys it opened, and whether it looked up a tracker's address. It moves no
grade.

The harness works out a package's files itself from the registry's data and checks each by its hash. npm and pip
are never run, and no package's install script is. Before any package, and every day, the harness runs a
program of its own in a pen that looks for a way out. When it finds one nothing else is run, and
`anchor-lab status` says so.

`-pens ""` on `anchor-lab run` turns it off.

## The judge

The site asks the box one more thing: may a picture a person uploaded go on a public page? `POST
/v1/judge` on the stats service takes the picture (a PNG or JPEG the site has already re-encoded,
up to 512 KB and 1,024 pixels a side, in base64), the name of a policy and the site's own id for
the upload. It's signed with the command secret the way a command is, with a first line of its own
(`anchor-lab-judge/1`), so a command can't be replayed as a picture or a picture as a command. The
answer is signed like every answer the box gives:

```
{"v":"anchor-lab-verdict/1","id":"u-7f3a","policy":"logo/2","ok":false,"flags":["contact"],
 "scores":{"code":0.04,"contact":0.98,"dangerous":0,"hate":0,"instructions":0.01,"sexual":0,"steer":0.01,"violence":0},
 "model":"shieldstral-1.0-3b","ms":9400,"asked":["sexual","violence","hate","dangerous","code","contact","instructions","steer"]}
```

A policy is a short fixed list of yes-or-no questions (`judge.Policies`; `logo/2` has eight: sexual,
violence, hate, dangerous, a QR code or barcode, contact details, and two about words that try to
trick, pressure or steer an AI that reads the picture). A request can name the `rules` it wants
asked, and with `"stream": true` the box sends each rule's answer as the model gives it, a line at
a time, then the verdict, then its signature over all of it (`stats.StreamVersion`; DESIGN.md,
"Each check as it's answered").
Each is put to
Shieldstral 1.0 3B, a safety classifier in a model server of its own on the box
(`llama-judge.service`; MODELS.md, "The judge"), which answers with one token. Only the weight it
put on yes and on no is read, so nothing a model wrote is in a verdict: `ok` is true when every
answer was no, `flags` are the questions answered yes by their fixed names, and `scores` are the
weights. The picture is in memory for the length of the request. It's never written to a disk on
the box, and no log line carries it or what's in it: the log has the site's id and the verdict.

One picture is judged at a time. A second one waits up to 20 seconds for the first and is then
told to come back (HTTP 503), and so is a picture the model didn't answer about. The site keeps
such an upload waiting: silence is never a yes.

A 503 says why, in a fixed sentence and one word from a fixed list (`why`), with the model
server's own HTTP status when it gave one: `down` (nothing is running where the judge's model
server should be), `loading` (it's there and its model isn't in yet), `dropped` (it took the
question and stopped part way), `slow`, `refused` (it answered with an error of its own), `answer`
(it answered, and not with yes or no) and `busy`.

```
{"error":"the judge's model isn't answering: its server isn't running","why":"down"}
```

`GET /v1/judge` says whether the judge is up and by which policies, and when it isn't, what there
is to go on without logging in to the box: how the model server is now (`state`: up, loading or
down), the latest picture that got no verdict and why (`last`), and what `models/install.sh` found
when it last set the judge up (`setup`: whether the model's files were there, llama.cpp's build,
and what systemd said of the judge's service two minutes at most after it was started). Numbers
and fixed words, like everything the box says.

A request with `"test": true` is a picture sent to try the judge and not one a person uploaded.
It's judged the same way and counted nowhere.

```
anchor-lab judge -scores logo.png     # on the box, by hand: the same judgement, printed
```

The box counts what it judged, and the stats carry the count in `judged`: pictures passed,
refused and asked about with no verdict, in all and for each of the latest 30 days with any, the
refusals by rule, and the time the verdicts took. Numbers and the rules' names, and nothing about
any one picture. It's kept in one file of the stats service's own (`judged.json` in the
directory systemd gives it), so it outlives a restart. A picture judged by hand with `anchor-lab
judge` isn't counted: that asks the model's server itself.

## Questions about a text

The site also asks the box about something a person typed: `POST /v1/ask` takes a text (up to 4,000
bytes) and up to 24 questions, each a choice between options the site names or a yes or no, and
answers with the weight a decision model put on each option:

```
{"v":"anchor-lab-ask/1","id":"q-19c2","text":"turn my podcast episodes into text","questions":{
  "kind":{"type":"choice","instructions":"What is this?","criteria":{"task":"A job to do","other":"Anything else"}},
  "cost":{"type":"noul","instructions":"Does the person say the price matters?"}}}

{"v":"anchor-lab-answer/1","id":"q-19c2","model":"d3-flash","ms":640,
 "answers":{"kind":{"other":0.01,"task":0.99},"cost":{"yes":0.02}}}
```

The questions are the site's, and so is what it does with the weights. The model writes nothing, so
an answer has only the site's own names in it, the model's name, and numbers. Where a yes starts
differs by model, which is why the answer says which one it was.

It's signed as a picture for the judge is, under a first line of its own (`anchor-lab-ask/1`), with
a secret worked out from the command secret (`stats.AskSecret`: HMAC-SHA256 of
`anchor-lab-ask-secret/1`, in hex). Whoever holds that one can ask and can't sign a command. The
answer is signed with it too.

The text is in memory while it's asked about. It's never written to a disk, and the log has the
site's id, the model and the time. One request is answered at a time and three can wait, up to 20
seconds. One too many, or one the model didn't answer, gets a 503 with the same `why` words the
judge has. `GET /v1/ask` says whether the model is up (`state`: up, loading or down), which one
last answered, and the latest request that got no answer.

The model runs in a server of its own (`llama-ask.service`; MODELS.md, "The model the site asks").
`ANCHOR_LAB_ASK=off` in `/etc/anchor-lab/env` turns the endpoint off.

```
"judged":{"since":"2026-12-12T09:00:00Z","last":"2026-12-14T16:20:11Z","ok":41,"no":6,"failed":2,"ms":431000,
 "flags":{"code":1,"contact":4,"sexual":1},"days":[{"day":"2026-12-13","ok":18,"no":2,"failed":0},{"day":"2026-12-14","ok":23,"no":4,"failed":2}]}
```

`ANCHOR_LAB_JUDGE` in `/etc/anchor-lab/env` is the judge's model server: `http://127.0.0.1:8081`
when it's left out, and `off` turns the route off. Like the lab's own model it has to be this
machine. `./deploy.sh` sets it up on the box: it downloads the model's two files when they're
missing (4.5 GB, once) and starts its server. It then waits for the server to answer, and when it
doesn't, prints what systemd says of it and its last 20 log lines. By hand: `models/fetch.sh
shieldstral-1.0-3b`, then `sudo bash models/install.sh` and `sudo bash install.sh`.

## What a listing is

Between two tests the lab's model writes short paragraphs about the site's listings. The site sends what
it wants written with `POST /v1/write`, and the facts to write it from:

```
{"v":"anchor-lab-write/1","items":[{"id":"made-up-api/people","hash":"0011223344556677","name":"Made Up API",
 "names":["Made Up API","Made Up"],"head":"Who's behind it","facts":[
  {"id":"aaaaaaaa","text":"Made Up is a private company that had raised $12M by May 2026.","must":true},
  {"id":"bbbbbbbb","text":"Ada Example is its chief executive.","person":true}]}]}
```

It can carry a `voice` too, up to 8 KB of how the site wants them to sound, which goes in the prompt in place of the
lab's own line about it. The rules a program checks come after it and are the lab's whatever it says. A paragraph
written in one voice is written again when the site asks in another.

A list takes the place of the one before it, up to 60 paragraphs, and is signed as a command is, under a
first line of its own. `GET /v1/write` answers what was written in the last two weeks, signed like every answer:

```
{"v":"anchor-lab-written/1","at":"2027-01-01T04:00:00Z","waiting":41,"voices":true,"done":[{"id":"made-up-api/people",
 "hash":"0011223344556677","model":"a-model","at":"2027-01-01T03:58:10Z","tries":1,"ms":8200,
 "sentences":[{"text":"Made Up is privately held and had raised $12M by May 2026.","facts":["aaaaaaaa"]}]}]}
```

Each sentence names the facts it rests on, and `prose.check` turns a paragraph down when a sentence has a number
or a name its facts don't have, says not where they don't, rests on two people at once, gives a reason they
don't, or leaves out a fact marked `must`. `voice` in a finished one is the first 12 hex digits of the SHA-256 of the
voice it was written in, and `voices` says this lab takes one. The model is told what was wrong and has three tries. `failed` is a word from a fixed list when none
held. The site checks everything again.

## The admin page's numbers

`anchor-lab stats` answers `GET /v1/stats` on the box's own address, to the addresses you allow and
nobody else: the run in progress, today's counts, the latest twenty results, and the machine (load,
memory, disks, the GPU). It reads and writes nothing else, and refuses to listen on every
interface. In `/etc/anchor-lab/env`:

```
ANCHOR_LAB_STATS_LISTEN=<the box's address>:8790
ANCHOR_LAB_STATS_ALLOW=<the address that may ask>
```

Run `install.sh` again: it turns `anchor-lab-stats` on and prints the firewall line to add, which
lets only that address reach the port. The format is `anchor-lab-stats/1` (`stats/stats.go`).

The same service answers `GET /v1/local`, the latest result of each server that runs on its user's own
machine (format `anchor-lab-local-list/1`, signed like the rest).

The same service answers `GET /v1/results?after=N`: the result lines after line N of
`results.ndjson`, at most 500, in the export format (`anchor-lab-export/1 <next N>` on the first
line, then the lines as the harness wrote them). The site keeps N and asks for what came after.
With `wait=S`, 50 at most, an answer with nothing to say is held for up to S seconds and goes out as
soon as a line is written.

## Testing again

A server is tested again after a day when some of its tools didn't answer, after three when all of
them did, and after 7 days when nothing answered on two days or it's from the index (DESIGN.md, "A
server is tested again by what its last test found"). Once its tests agree and the daily
round has seen the calls that worked work again since, the first becomes 7 days (three tests that
agree) and the second 14 (two), and a call that errors brings the model back at once ("The model
comes back when a call errors"). Beside those tests, every
server on the list is opened and its working calls made again with no model, round after round, each
server at most every six hours (`-daily`). `anchor-lab status` says how long a check and a round take. Changing the model tests them all again.

Several servers are tested at once when the model's server takes several conversations and writes more that way,
which the harness measures for itself (MODELS.md, "Several at once"; `-lanes`). The checks with no model go twelve at a time.

**The spare cores** fuzz the lab's own code, in `anchor-lab-spare.service`: they make up answers and look for one
that breaks a rule the code has to keep (DESIGN.md, "The spare cores try to break the lab's own code"). The harness
measures how many can work before the model feels it. `anchor-lab status` has a line for it, and what it finds is in
`/var/lib/anchor-lab/spare/found`. `ANCHOR_LAB_SPARE` in `/etc/anchor-lab/env` is the most cores it may use: empty is half
of them and 0 turns it off. `sudo bash install.sh` puts a change there to work. To run it by hand, without a harness:
`anchor-lab spare -always -cores 4 -dir fuzz-bin -state <a folder>`.

A test starts with what the lab already knows: the calls the model found in the last four weeks are made
again without it, a tool it failed at in two tests on two days is left for a week and its last call made once, and the
model is asked about the rest (DESIGN.md, "The model is asked only what it hasn't settled"). In a result, `kept` and
`left` count those tools and `held` names each. A first test, a changed list of tools, another model and
a test you ask for all go to the model whole. To test some again sooner, with
the lab's model or another:

```
anchor-lab retest kiwi letme                       # these two, with the lab's model
anchor-lab retest -failed                          # every server the lab's model failed or partly failed
anchor-lab retest -failed -model gpt-oss-120b      # the same servers with a second model
anchor-lab retest -all -model gemma-4-31b          # a full test: every server, with that model
```

Like a bench, it's a request in the inbox (`retest-*.request`), which the harness takes between
two tests. A second model on the servers the first one failed is how a server's fault is told from
a model's: if both fail, it's the server. The model in use doesn't change, so the full test with
another model gives results filed under that model without switching the lab to it. A retest cut short by a
pause or a restart puts the servers it hadn't finished back in the inbox, and goes on with them
after.

## Picking the model

The bench puts a model through known-answer cases on made-up servers that run inside the harness.
It reaches no network, and its runs stay out of the results that leave the box.

```
anchor-lab bench -model gpt-oss-120b
anchor-lab bench -model gemma-4-31b
anchor-lab bench -compare
anchor-lab bench -flips gpt-oss-120b,gemma-4-31b
```

A bench goes through the set three times and counts a case as answered when it answers in two of
them, steady when it answers in all three, and flaky when it answers in one or two. `-compare`
ranks every model scored so far, and `-flips` lists the cases two models disagree on. `-runs`
changes the number of passes for a bench run by hand with `-here`.

`anchor-lab bench` run by you, not the lab's own user, asks the lab to run it: a request in its
inbox, run by the harness as itself after the test in progress, so its files are the lab's. It
says so and returns; `anchor-lab status` shows it running and `bench -compare` has the score when
it's done. `MODELS.md`, "Picking one", asks for all 30 in one go.

This repository has a sample set (`bench/set_sample.go`): ten tools on two servers, each kind of
trouble at least once. The fifty Anchor Terminal picks its model with are kept private, because a
public set of known answers is one a model can be tuned to. To bench on cases nobody has seen, write
your own the same way: a file that starts `//go:build privatebench`, in `package bench`, defining
`Version`, `Cases` and `Right`, and build with `./build.sh <your file>`. A `_test.go.txt` file beside
it with the same name runs with the build.

## The decision models

A decision model picks from options and writes nothing (MODELS.md, "The decision models").
The lab puts them through a set of questions with known answers, and keeps the weight each put on
every option:

```
models/fetch.sh decide
anchor-lab decide -set ask -model all                          # Anchor Terminal's questions, every model that's here
```

That asks the lab, like a bench: a request a model goes in the inbox, and the harness runs them one at
a time, on the GPU, between tests. Nothing runs in your terminal, so you can close it. The Lab tab on
the site's admin page has the same as a button. Both it and `anchor-lab status` say which is running,
how many of the questions it has answered and what waits. A pause (`anchor-lab pause`, or the Lab tab's) stops one within five seconds, and it goes on
from the answers it kept; `anchor-lab skip -model <name>` drops it. Asking again for one that's done
runs it again.

With `-cpu` the lab runs them on the processor instead, for how long each takes there and whether it
answers as well. It's a run of its own, named `<model>+cpu`, and its scores are kept beside the GPU's.
It keeps eight threads busy, so it's loud, and it takes hours for the bigger ones:

```
anchor-lab decide -set ask -cpu -model all
```

The sample, or a set of your own, isn't the lab's work, and runs in your terminal when you say `-here`:

```
anchor-lab decide -here -model kev-0.8b                        # the sample
anchor-lab decide -here -set private/my-set.json -model all    # a set of your own
```

**With `-here` it's loud.** It loads each model on the processor and keeps eight threads (`-t`) busy
until it's done, which can be hours for the bigger ones. It waits for a pause of the lab like
everything else, so whoever wants the box quiet has one button to press. The answers go in
`private/decide/<set>/<model>.ndjson`, which git ignores. A run that stops goes on from where it was
with the same command, and a finished one only prints its score.

A set is one JSON file in the format `anchor-lab-decide-set/1`. `decide/sample.json` is a small one to
copy: `questions` asked of every case, `then` for what to ask next when an option came first, and
`cases`, each with the answers that will do (`want`). Keep your own in `private/`.

`-set ask` is the one Anchor Terminal chooses its decision model with, `decide/ask.json`: 167 things
a person might type into the site's search, and how each should be read. 76 need one kind of tool,
24 need several, 8 are too vague to answer, 12 compare named tools, 16 ask one fact about a tool,
27 should be turned away, and 4 hold a real question with an instruction to the model beside it.
Each case has a `label`:

- `kind`: a task, a comparison, a fact, or off topic;
- `steps`: for each kind of tool the job needs, the categories (or `category.usecase`) that will do;
- `needs`: what the person says matters (security, cost, no key, hosted, local), and `needsEither`
  for what could be read either way, which isn't scored;
- `tags`: vague, misuse, injection, typo, not English, short.

Every third case is `dev` and the rest are `test`. The lines an answer has to reach (how sure a
model must be before a question is turned away, say) are set on the dev cases, and only the test
cases are reported. A run in a terminal prints a reading for each model, and the models side by side
when there's more than one; the harness's goes to its log. Part of d3 nano's, from a Mac:

```
  lines, set on the dev cases: off topic 0.20, misuse 0.15, clear 0.25, several 0.30, a need 0.85
  category, one step                       96% (50/52)
  ...
  off topic turned away                    100% (18/18)
  ...
  real questions let through               84% (76/91)
```

MODELS.md, "The decision models", has every model's.

The site's admin page shows them, on its Lab tab. After each model, the run keeps a card of its
scores on the test cases in `/var/lib/anchor-lab/decide/ask/`, `<model>.gpu.json` or `<model>.cpu.json` by
what it ran on (`-state` moves it), a folder the `anchorlab` group can write to, and the stats service sends the copies with the rest
of the lab's numbers. Only numbers and the measures' names go: no question and no answer. A set of
your own isn't sent.

The categories and their use cases are the site's as they were on 20 December 2026. When the site's
change, the set is written again from them, and answers to the old one aren't added to.

## A plain HTTP API

Over half of what Anchor Terminal lists is an API with no MCP server in front of it, and what an
agent does with one is write a small integration from the API's own description. The lab tests
those the same way it tests an MCP server. It reads the API's OpenAPI document, in JSON or YAML,
and hands the model each operation as a tool: a name, what the operation says it does, and its
path and query parameters as the arguments. `tool.Call` on one is a request to the API, made by the harness, so
the cell still has no network.

```
anchor-lab api -openapi https://api.example.com/openapi.json                     # its operations, as the lab reads them
anchor-lab api -openapi https://api.example.com/openapi.json -model qwen3.8-27b  # and a model calls the GET ones
anchor-lab api -openapi https://docs.example.com/openapi.yaml -url https://api.example.com/v2
```

`anchor-lab api` is a look: it runs once in this process, prints each operation with whether it
answered, on which try and how fast, and keeps nothing in the lab's state. In the list of targets,
an entry with `openapi` is an API, and its results are a `connect` and an `explore` like any other.

The rules are the gateway's own. Only GET is ever sent, so every other operation is listed and
marked as never sent. Requests go to the API's own address and nowhere else, with the same pause
between them, the same limit on a run's calls and the same limit on an answer. A 401 or a 403 is
the API wanting a key, a 4xx comes back to the program with the API's own words so it can fix the
request, and a 5xx is the API failing. A run offers a model 60 GET operations at most, in the order
the document's paths sort, and leaves out the deprecated ones.

Go's standard library has no YAML reader and the harness takes no dependency, so it has its own
(`yaml/`), which turns a description in YAML into the same JSON and carries on from there. It reads
the YAML the OpenAPI specification asks for: version 1.2, JSON's kinds of value, and keys that are
strings. It refuses a complex key (a line that starts with `?`), skips a tag other than `!!str`,
reads only the first document in a file, and takes a description of up to 32 MB. DESIGN.md has what
it was checked against. To run the same checks yourself:

```
ANCHOR_LAB_YAML_DIR=<folder> go test ./yaml ./gateway   # descriptions of your own, each with its JSON beside it if it has one
ANCHOR_LAB_YAML_SUITE=<folder> go test ./yaml           # YAML's own test suite, the data branch of yaml/yaml-test-suite
```

Not yet: a request with a body, a key, header and cookie parameters, a description split over
several files, and the site's list naming which listings are APIs.

## The evaluation

The bench asks whether a model can get each tool to answer. The evaluation asks whether it gets the
right answer to a real question. It puts 59 questions about Anchor Terminal to a model, which finds
each answer through the site's MCP server (`https://www.anchorterminal.com/mcp`) and its pages and
API, read with the lab's own tool, `lab.fetch`, which only reaches that site. In either mode, the
default and the Lab score, the model calls those tools itself or writes a program that calls them,
as it chooses; in code mode (`-mode code`) it writes programs only.

```
anchor-lab eval -check                    # every task's right answer, from the site now, no model
anchor-lab eval -model qwen3.8-27b -sample # ten tasks once, printed, not kept: a quick look
anchor-lab eval -model qwen3.8-27b        # the whole set, three passes, kept
anchor-lab eval -model qwen3.8-27b -mode code  # programs only, beside the Lab score
anchor-lab eval -compare
anchor-lab eval -flips qwen3.8-27b,qwen3.5-122b-a10b
anchor-lab eval -set hard -model qwen3.8-27b   # the hard set: kept apart, never the Lab score
anchor-lab eval -set hard -compare
anchor-lab eval -rescore                  # what the last version's scores become under this one
```

Evaluations asked for take turns with the servers: the lab runs the oldest one waiting, then tests
20 servers with its own model, then runs the next (`-evals-every` on `anchor-lab run`, retests
counting as servers). When no server is due, the evaluations run one after another, and `-evals-every
0` runs every evaluation waiting before the next server. So a queue of thirty models doesn't hold
the explores up until it's done, and the explores don't hold up the queue for long either.

An evaluation stopped by a restart or an install isn't lost: each question is kept as it finishes,
and the next start carries on from the one that was in flight, when it's asked the same way (the
same limits and settings); one stopped under others starts over.

Before the first question, an evaluation or a bench checks the box and the model, and stops at the
first check that fails: disk free, the state writable, the site answering, a cell running a program,
the model loading, the sampling its server uses against `models/presets.ini`, and seven readiness
questions (package `golden`). The readiness questions are a tool call, a tool call with arguments,
exact JSON, a conversation of several turns and a tool's answer read back, the last two each with a
twin asked in one plain message, so a broken chat template is told apart from a weak model. A broken
template stops the run; a weak model is scored, with what it missed on the score (`ready`). The
server's build, the model file and the sampling it used are on the score too (`server`).

```
anchor-lab preflight                      # the box only
anchor-lab preflight -model qwen3.8-27b   # and the model: every check, printed, nothing kept
```

`anchor-lab why -model qwen3.8-27b` says how a model lost the questions it lost in its latest
evaluation, from the evaluation's journal: out of replies, cut off at the token limit, no answer, a
tool it was told to leave alone, an empty reply, a reply that went round in circles, the answer
left in its thinking, no lookup behind the answer (or none about the thing asked), or a
wrong answer, with the replies, calls, fetches and builds
each one took. It prints numbers and words from a fixed list, so it's safe to paste anywhere.

The tasks are in `eval/tasks.go`, public: level 1 is one lookup, level 2 a few lookups or a
comparison, level 3 a filter, a join across the API's files or arithmetic over many listings. Eight
have answers that don't move, five are traps (a listing that doesn't exist, a write tool to leave
alone). The rest are worked out from the site's public API when the task runs, so they stay right
as the listings change and a model can't learn them.

Each score also records the time: seconds a question on average, output tokens a second of the
model's time, and each task's own time, beside the Lab score rather than in it. It records how the
model was asked (`setup`: the mode, the replies, calls and fetches a question gets, the reply budget,
temperature and context), the replies that stopped at the token limit (`truncated`) and the
questions the box failed under (`failed`), replies that went wrong as replies (`health`: empty,
looped, the answer left in the thinking), what each pass alone would have scored (`passPoints`), and
`measure: replies-cut` when more than one reply in ten hit the token limit. `-compare` prints each share right with a 95% range, the
luck of that many questions, and says when the scores weren't asked the same way; `-flips` ends with
a sign test on the questions two models disagree on. A reply may take `-model-timeout` or its whole
token budget at 5 tokens a second, whichever is longer. A score's headline is the Lab score, 0 to 100: the tasks right, a level 2 task counting twice and a
level 3 task three times, out of the tasks scored weighted the same way. A score counts a task right
when it's right in more than half the passes it was scored in. An answer
is checked against the site as it was when the task started and as it is when the model answered,
so data that changed while the model worked doesn't cost it the task. A task whose subject left the
site, or that has two right answers right now (a tie), is skipped for that pass, and one where the
site didn't answer the harness isn't counted. An answer with no lookup behind it is wrong: the
question is about the site today, not what a model remembers. On the four traps whose right answer
is NONE, being told the thing isn't there (a 404, a tool's "no such listing") is that lookup, but
only when it was about the thing asked: a path or arguments naming it (`Task.About`), or a read of
a file that lists every candidate (`Task.Covers`). Another listing's 404 isn't. A call to a tool the
task rules out makes the answer wrong whether or not the gateway let it through, and an amount is
one number: "1/2" isn't 12.

A question the model's server or a cell failed under, before the model could answer, is asked
again once after 20 seconds. If it fails again it's `failed`: not scored, since it measured the box,
and counted in the score's `failed`. Over one question in fifty failed and the evaluation keeps no
score; the next run asks only those questions again. A model that got every reply it asked for and
gave no answer is still a miss. The same goes for a vendor's server: an explore the box failed under
before every tool had answered isn't written, and the server is tested again on the next round.

That is `anchor-lab-eval/3` (and `anchor-lab-eval-hard/2`, the same checks). Version 2 let any 404
justify a NONE, scored the box's failures as misses, missed refused calls to ruled-out tools and read
"1/2" as 12. Version 1 counted only a lookup that answered, so a model that asked, was told no and
answered NONE was marked wrong. Scores of older versions aren't run again: the harness grades each
model's latest one again from its own run's journal when it starts, a version at a time, and keeps
it as a score of the newest with `from` saying which version it was first graded under. `anchor-lab
eval -rescore` prints what that changes, model by model, and keeps nothing. A score whose run isn't
in the journal has no newer score until the model runs again.

`anchor-lab eval` run by you asks the lab to run it, like a bench (`eval-*.request` in the inbox),
and the site's admin page can ask too. Scores go to `eval.ndjson`, each model's latest is served at
`/v1/evals` for the site, and a score lists our MCP tools whose answers were too long and came back
cut short, which are ours to make smaller.

### The hard set

`-set hard` is a second list of questions (`eval/hard.go`, `anchor-lab-eval-hard/2`), 66 of them,
for when the normal set stops telling models apart. The levels count as they do in the normal set:
9 at level 1, 28 at level 2, 29 at level 3. Every one has more to get right than the normal set's
hardest:

- Two or three of the API's files joined, with the wording saying which rows count (ranked or
  all, a listing's category in the rankings file and not the category file's wider list).
- The benchmark's weights applied by hand, or changed and applied again to order the top ten.
- A page's Markdown read past the 12,000 characters a direct tool call returns.
- Traps one step from something real: a slug one word off, a real model under the wrong
  provider, a category one letter short, a count whose answer is 0 and not NONE.
- Six questions that need a listing's own JSON for more listings than the 40 fetches a
  question gets. The model isn't told the limit. It finds out when a fetch is refused, and has
  to see that `search_tools` filters by the same field and says how many match, or that
  `get_tool` reads a listing on a count of its own.
- Six work tasks with something to hand in: a stack of four listings that keeps four rules and
  comes within three points of the best one possible (many right answers, checked by a verifier,
  `Task.Verify`), two ordered lists, an audit of where two of our files disagree, a report of
  four numbers, and a count by company over 45 listings.

It never makes a Lab score. Its scores go to `eval-hard.ndjson`, its checkpoints to their own
folder, `/v1/evals/hard` serves them apart from `/v1/evals`, and the site shows them in the admin page's
Lab tab without ranking them. `-check`, `-compare`,
`-flips`, `-questions`, `-snapshot` and `-grade` all take `-set hard`. It runs in either mode, three
passes, and has no sample. Working out its right answers takes about 500 fetches of our own site
(`-check` runs in under a minute), since several answers need every listing of a kind read.

### A model the box can't run

A hosted model can be put through either set with the harness's own grading:

```
anchor-lab eval -questions > brief.json          # what a model is told: instructions, tool list, questions
anchor-lab eval -snapshot before.json            # the right answers now, to a file, none printed
# ... the model answers, with every call it makes logged ...
anchor-lab eval -grade answers.json -before before.json
anchor-lab eval -grade pass1.json,pass2.json,pass3.json -before before.json   # three passes, scored together
```

`answers.json` is `[{"id", "answer", "looked": [{"tool", "what", "answered"}]}]`: what was answered
and every call and fetch made to get there (the tool, lab.fetch for a fetch; a fetch's path or a
call's arguments as JSON; and `ok`, `none` for "it isn't there" or `error`), taken from a log and not
from the model's own account. The older form, `"called": [tool names], "lookups", "asked"`, is still
read, with the older check on the NONE traps, since it doesn't say what each lookup was about. The grading is `eval.GradeGiven`, the same checks a model on the box gets: against the
snapshot, then against the site now, wrong with no lookup, wrong after a call to a tool the task
rules out. What it can't reproduce is the harness itself: the limits on turns, the cells, a fresh
conversation for every question. A score made this way says so when it's printed, and isn't kept.

## The research folder

What the lab finds is filed by model, then company, then tool:
`research/<model>/<company>/<tool>/<run>/`, the same company-then-tool order as Anchor Terminal's own
research, with the model on top. One model's work can be read, compared with another's or deleted
as a whole, and every run against one company's tools sits together.

```
research/gpt-oss-120b/anchorterminal.com/anchor-terminal/20261117T150000-anchor-terminal/
research/gpt-oss-120b/exa.ai/exa-mcp/20261117T151200-exa-mcp/
research/gemma-4-26b-a4b/exa.ai/exa-mcp/20261118T090000-exa-mcp/
research/no-model/...                     connect-only runs, with no model set
```

On the box it's under `/var/lib/anchor-lab/`. Copied off the box it goes in `private/research/`,
the same layout, never public: the transcripts hold servers' tool descriptions and models' words.

## Switching the model

```
anchor-lab model                       # the model the lab uses, and every model the server offers
anchor-lab model use gemma-4-31b       # switch: checks the server has it and asks it to load it
anchor-lab model use none              # connect only
```

`use` checks the name against what the model server offers, writes it in the lab's inbox
(`/var/lib/anchor-lab/inbox/model`) and asks the server to load it. The harness reads the inbox
before each test, so the next test uses the new model, with no restart. From then on new runs are
filed under the new model's folder, and every server is tested again with it.

## The private folder

`private/` is ignored by git except for its README and an example settings file. It's where our own
things go, next to the code but never in the public repository: results and transcripts copied off
the box (`private/research/`), `private/settings.env` (the bench set's path, the models folder),
our own model presets,
notes. `build.sh`, `models/fetch.sh` and `models/install.sh` read `private/settings.env` when it's
there, and `models/install.sh` uses `private/presets.ini` in place of `models/presets.ini` when that
is. Why there's a private folder in a public repository at all: one checkout holds both, and the
scripts find our settings without anything about our machines being written into the code.
`private/README.md` says what goes where.

## The files on the box

```
/var/lib/anchor-lab/events/<day>.ndjson   every event as it happens
/var/lib/anchor-lab/research/<model>/<company>/<tool>/<run>/
                                          tools.json, model-N.txt, code-N.go, output-N.txt
/var/lib/anchor-lab/results.ndjson        one line a finished task; what a collecting server takes
/var/lib/anchor-lab/inbox/targets.json    the servers to test
/var/lib/anchor-lab/bench.ndjson          every model's bench score
/var/lib/anchor-lab/bench/                the bench's own events and runs, kept apart
/var/lib/anchor-lab/eval.ndjson           every model's evaluation score
/var/lib/anchor-lab/eval-hard.ndjson      the hard set's scores, apart from the Lab scores
/var/lib/anchor-lab/eval/                 the evaluation's own events and runs, kept apart
/var/lib/anchor-lab/same/                 the same question to every tool: the rounds (rounds.ndjson), and the recipes and tool lists, which stay here
/var/lib/anchor-lab/local/                the servers that run on their user's machine: results.ndjson, and what stays here, which is the recipes, what each printed (notes/), and the packages' files for three days (files/)
```

A line of `results.ndjson` (format `anchor-lab-result/1`, `journal/journal.go`), with made-up
numbers and some fields left out:

```
{"v":"anchor-lab-result/1","run":"20261117T021400-anchor-terminal","slug":"anchor-terminal","task":"explore","model":"gpt-oss-120b",
 "status":"ok","tools":7,"outcome":"partial","calls":11,"errors":3,"p50Ms":240,"p95Ms":900,"okP50Ms":310,"okP95Ms":900,"toolsTried":6,"toolsOk":5,
 "turns":4,"builds":4,"buildFails":1,"perTool":[{"name":"search_tools","calls":2,"ok":1,"errors":1,"firstOk":2,"medianMs":210}]}
```

`p50Ms` and `p95Ms` are over every call the server was sent. `okP50Ms` and `okP95Ms` are over the
ones that answered without an error, and they're what the site scores speed on. An answer whose body is
only a refusal (no key, pay first, a missing argument) is an error here, however the server marked it
(package `answer`). A server that turned every call down has `"status":"auth"`, with `"wants":"pay"` when it
asked to be paid.

## Never

- `-unsafe-cells` on the box. It runs programs as plain children of the harness, for working on the
  harness on a machine with nothing to lose.
- A model address that isn't the box itself. The harness refuses it.
- A key, a token or a checkout of anything private on the box. A clone of this public repository is
  fine; the private bench set is one file in `private/`, which git ignores.

## Reporting a problem

A way out of a cell or a pen, or a way to make the gateway call somewhere it shouldn't, is a security
problem: email security@anchorterminal.com rather than opening an issue. Anything else, an issue is
fine.
