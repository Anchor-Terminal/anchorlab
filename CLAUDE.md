# Working in this repository

The harness Anchor Terminal tests the tools it lists with. README.md is how to run it, DESIGN.md is
why it's built this way. This repository is public: nothing about our own machines goes in it (no
addresses, hostnames, users or paths of the lab box or the site's server), and neither does the
private bench set.

- Go, standard library only. No dependency gets added.
- `go test -short ./...` is quick; `go test ./...` also compiles and runs real programs. Run both
  before a pull request, and `./build.sh` once.
- The private bench set lives in Anchor Terminal's own repository (`tools/lab/`). `build.sh <file>`
  copies it into `bench/` as `zz_private.go` for one build and removes it after. Never commit a
  `bench/zz_private*.go`; `.gitignore` names them. The public sample is `bench/set_sample.go`.
- The formats are contracts with the site: `anchor-lab-result/1` (`journal/journal.go`),
  `anchor-lab-stats/1` (`stats/stats.go`), `anchor-lab-targets/1` (`targets/targets.go`),
  `anchor-lab-judge/1` and `anchor-lab-verdict/1` (`judge/judge.go`), `anchor-lab-ask/1` and
  `anchor-lab-answer/1` (`ask/ask.go`), `anchor-lab-same/1` (`same/same.go`),
  `anchor-lab-write/1` and `anchor-lab-written/1` (`prose/prose.go`). A change
  to what a field means is a new version, and the site's side changes in the same breath.
- A stranger's text goes to a model's server through `plain/` and no other way: `brain` and `ask` do
  it on the way out, and `TestEveryWayToAskAModel` fails when code asks a model somewhere new. A
  name from a server is one line (`plain.Line`) wherever the harness writes it, a terminal included.
- Code that reads what a stranger sent has a rule in a `fuzz_test.go` beside it, and only there: the box's
  spare cores run those files' targets (`cmd/anchor-lab/spare.go`).
- What leaves the box in a result or the stats is numbers and words from fixed lists. A field that
  would carry a tool's description, an error message or a model's words doesn't go in either. There
  are two exceptions. A run's transcript is sent signed to the site on request for an admin to read,
  and kept nowhere off the box. And the paragraphs about listings (`prose/`) are a model's words, from
  facts the site sent and nothing else: no stranger's text ever goes into that prompt.
- A key we're given for a server is sealed to the box (`seal/`) and opened only by the harness.
  Never write one in plain text in a file, a log, a test fixture or a command, and never let the
  model, a program or a result see it.
- Every change goes on its own branch, `claude/<short-slug>`, and lands through a pull request that
  Vlad or Quynh merges. Never push to main. Base every pull request on main, never on another
  pull request's branch: a stacked one merged after its base goes into a branch that's deleted,
  and never reaches main (#4 did, on 17 November 2026).
- Commit as whoever runs the session. This repository is public, so a commit never carries a
  personal address that isn't public already:
  - `superkova` is Quynh: `Quynh Tran-Thanh <217777531+superkova@users.noreply.github.com>`, the
    GitHub noreply address, set in the clone's own config. Never a personal email.
  - Anything else is Vlad: author `Vlad Cealicu <me@vladcealicu.com>`.
- Either way, no `Co-Authored-By` or session lines in commit messages, and no "Generated with"
  footer in a pull request's description.
- `private/` is ignored by git, apart from its README and `settings.example.env`. Results,
  transcripts, our settings and anything else that's ours go there, never anywhere else.
- MODELS.md and `models/` are how the models run. A new model or build is a line in
  `models/models.txt` with its size and SHA-256 from the Hub, a section in `models/presets.ini` with
  its publisher's sampling, and a row in MODELS.md.
- The box builds from a clone of this public repository (`git pull`, `./build.sh`, `install.sh`).
  Nothing private is cloned there; the private bench set is one file in its `private/`.
- The list of servers to test comes from Anchor Terminal's public API (`anchor-lab targets`), and
  what the lab finds is filed as `research/<model>/<company>/<tool>/<run>/` (`journal.Folder`).
- Debian first, on the box and in every instruction here. Install from Debian's own archive
  (trixie, then trixie-backports) and nothing else unless there's no way round it: no third-party
  apt repositories, no install scripts piped to a shell, no pip, npm or snap, no downloaded
  binaries. When something has to come from elsewhere, DESIGN.md says what and why. Today that's
  llama.cpp, built from its source, the model files from Hugging Face, and the packages the lab
  tests with the Node they run on, which are only ever opened in a pen.
- Nobody's package is run outside a pen, in a test or by hand on any machine. The tests have made-up ones.
- `anchor-lab-local/1` (`local/local.go`) and `anchor-lab-local-list/1` (`stats/local.go`), what the pens
  find, are contracts with the site like the formats above.
- No sudo, apart from installing (`install.sh`, `models/install.sh`). Running the lab works as an
  ordinary user in the `anchorlab` group: what a person does to a running lab is a file in its
  inbox that the harness acts on as itself. A new command that needs root to use is a design to
  change, not a `sudo` to add to the docs.
- Decisions go into DESIGN.md in the same pull request, with the reason.
