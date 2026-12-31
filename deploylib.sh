# deploylib.sh: what deploy.sh uses to choose, to keep time and to keep a log. Sourced, bash only.
#
# Kept in $keep (~/.local/state/anchorlab):
#   deployed.code     every file the installed lab was built from, with its hash, from the last
#                     deploy that worked
#   deployed.commit   that deploy's commit
#   deploy-times.tsv  <UTC time> <step> <seconds> <done|failed>, a line a step
#   deploys.log       a line a deploy, with the commits it brought under it
#   deploy.lock       held while a deploy runs

keep="${XDG_STATE_HOME:-$HOME/.local/state}/anchorlab"
times="$keep/deploy-times.tsv"
tty=0; [ -t 1 ] && tty=1
step="" step_t=0 ticker="" t0=$(date +%s) done_steps=()

wipe() { [ "$tty" = 0 ] || printf '\r\033[K'; } # the status line, when there's one

# line prints a line with the date and the time before it, dimmed on a terminal: the machine's own
# clock, the one journalctl shows, so a line here and one in the lab's log can be put side by side
line() {
    wipe
    if [ "$tty" = 1 ]; then printf '\033[2m%(%F %T)T\033[0m  %s\n' -1 "$*"; else printf '%(%F %T)T  %s\n' -1 "$*"; fi
}
note() { line "   $*"; }
# notes is note for each line of what's piped in
notes() { local l; while IFS= read -r l || [ -n "$l" ]; do note "$l"; done; }
die() { wipe; printf '\n%(%F %T)T  deploy: %s\n' -1 "$*" >&2; exit 1; }

# dur 192 is 3m12s
dur() { if [ "$1" -ge 60 ]; then printf '%dm%02ds' $(($1 / 60)) $(($1 % 60)); else printf '%ds' "$1"; fi; }

# usual STEP is the median of its last five finished runs, 0 with none
usual() {
    [ -f "$times" ] || { echo 0; return; }
    awk -F'\t' -v s="$1" '$2 == s && $4 == "done" { print $3 }' "$times" | tail -n 5 | sort -n |
        awk '{ v[NR] = $1 } END { print NR ? v[int((NR + 1) / 2)] : 0 }'
}

# say STEP ends the step before and starts this one, with how long it usually takes when that's
# long enough to wonder about
say() {
    step_end "done"
    step="$1" step_t=$(date +%s)
    local u; u="$(usual "$1")"
    wipe
    echo
    if [ "$u" -ge 5 ]; then line "== $1, usually $(dur "$u")"; else line "== $1"; fi
}

# step_end done|failed writes down how long the step took
step_end() {
    [ -n "$step" ] || return 0
    local s=$(($(date +%s) - step_t))
    mkdir -p "$keep"
    printf '%s\t%s\t%s\t%s\n' "$(date -u +%FT%TZ)" "$step" "$s" "$1" >> "$times"
    [ "$s" -lt 5 ] || note "took $(dur "$s")"
    [ "$step" = "done" ] || done_steps+=("$(printf '%-34s %7s' "$step" "$(dur "$s")")$([ "$1" = "done" ] || echo "  $1")")
    step=""
}

# watched runs a command with its output indented, and on a terminal keeps a line under it that says
# how long the step has been going. It fails as the command does.
watched() {
    local r=0
    if [ "$tty" = 1 ]; then
        local u of=""; u="$(usual "$step")"
        [ "$u" -lt 5 ] || of=" of about $(dur "$u")"
        ( trap 'exit 0' TERM; while sleep 1; do printf '\r\033[K   … %s%s' "$(dur $(($(date +%s) - step_t)))" "$of"; done ) 9>&- &
        ticker=$!
    fi
    "$@" 2>&1 | notes || r=$?
    quiet_ticker
    return "$r"
}
quiet_ticker() {
    [ -n "$ticker" ] || return 0
    kill "$ticker" 2>/dev/null || true
    wait "$ticker" 2>/dev/null || true
    ticker=""; wipe
}

# code_list is every file the installed lab comes from with its hash: what's in the clone, edits not
# committed among them, our settings and the private bench set, and the Go it's built with. Notes,
# tests and the deploy itself aren't in what's installed, so they aren't in it. A file nobody
# thought of is, so the mistake it can make is an install that wasn't needed.
code_list() {
    {
        git ls-files -co --exclude-standard | grep -vE '(^|/)[^/]*\.md$|_test\.go$|^LICENSE$|^\.gitignore$|^\.claude/|^deploy(lib)?\.sh$|^models/fetch\.sh$|^private/settings\.example\.env$' || true
        git ls-files -co --exclude-standard '*/fuzz_test.go' # tests that are installed: the spare cores run them
        printf '%s\n' private/settings.env
        if [ -n "${ANCHOR_LAB_BENCH_CASES:-}" ]; then printf '%s\n' "$ANCHOR_LAB_BENCH_CASES"; fi
    } | sort -u | while IFS= read -r f; do
        if [ -f "$f" ]; then printf '%s\t%s\n' "$f" "$(sha256sum < "$f" | cut -d' ' -f1)"; fi
    done
    printf 'the Go it is built with\t%s\n' "$(go version)"
}

# changed OLD NEW names what differs between two of those lists
changed() { sort "$1" "$2" | uniq -u | cut -f1 | sort -u; }

# parts reads those names and prints what has to be installed: "models" when only the model
# server's installer or units changed, "models lab" for anything else, nothing for no names
parts() { awk '/^models\/install\.sh$|^systemd\/llama-/ { m = 1; next } NF { l = 1 } END { if (l) print "models lab"; else if (m) print "models" }'; }

# few prints the first five of the names it reads on one line, and how many more there are
few() { awk 'NR <= 5 { s = s (NR > 1 ? ", " : "") $0 } END { if (NR > 5) s = s " and " NR - 5 " more"; print s }'; }

# report ends the deploy with each step and how long it took
report() {
    echo
    line "== $1 in $(dur $(($(date +%s) - t0)))"
    [ "${#done_steps[@]}" = 0 ] || printf '%s\n' "${done_steps[@]}" | notes
}

# log_deploy RESULT WHAT puts this deploy in the log, with the commits since the last that worked
log_deploy() {
    local from; from="$(cat "$keep/deployed.commit" 2>/dev/null || true)"
    mkdir -p "$keep"
    {
        printf '%s  %s  %s, %s, %s\n' "$(date -u '+%Y-%m-%d %H:%M UTC')" "$(git rev-parse --short HEAD)" "$1" "$2" "$(dur $(($(date +%s) - t0)))"
        if [ -n "$from" ] && git merge-base --is-ancestor "$from" HEAD 2>/dev/null; then git log --format='    %h %s' "$from..HEAD"; fi
    } >> "$keep/deploys.log"
}

# show_log prints the last ten deploys, newest first
show_log() {
    [ -f "$keep/deploys.log" ] || { echo "no deploys logged yet"; return; }
    awk '/^[0-9]/ { n++ } { e[n] = e[n] $0 "\n" } END { for (i = n; i > 0 && i > n - 10; i--) printf "%s", e[i] }' "$keep/deploys.log"
}

show_times() {
    [ -f "$times" ] || { echo "no deploys timed yet"; return; }
    cut -f2 "$times" | awk '!s[$0]++' | while IFS= read -r s; do printf '%-34s %s\n' "$s" "$(dur "$(usual "$s")")"; done
}
