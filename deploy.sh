#!/usr/bin/env bash
# deploy.sh: bring the lab box up to date in one go, and the lab carries on where it was.
#
#   ./deploy.sh            pull, then install what changed since the last deploy, if anything did
#   ./deploy.sh -full      pull, then build and install everything, whatever changed
#   ./deploy.sh -plan      say what a deploy would do with the files here now, and do nothing
#   ./deploy.sh -no-pull   deploy what's checked out, without pulling
#   ./deploy.sh -llama     a full one, with llama.cpp pulled and rebuilt in its checkout first
#                          (LLAMA_CPP in private/settings.env; when it's empty the checkout is
#                          looked for, or cloned to ~/llama.cpp, and the path written there)
#   ./deploy.sh -log       the last ten deploys and what each brought
#   ./deploy.sh -times     how long each step usually takes
#
# Run it as yourself from the box's clone of this repository, the first time too. It builds in the
# clone as you and asks sudo only for the two installs, install.sh and models/install.sh. sudo asks
# for your password once, when there's something to install and before the build, and nothing after
# that waits for an answer.
#
# In order:
#   1. git pull, fast-forward only, on main
#   2. the choice: the files the lab is built from, against the list the last deploy that worked
#      kept (deploylib.sh). Nothing changed, or only notes and tests: steps 3, 4, 6, 7 and 8 are
#      passed over, and the lab works on through it
#   3. ./build.sh: vet, the short tests and the binary, with the private bench set when
#      private/settings.env names one
#   4. with -llama: llama.cpp pulled and built in its checkout
#   5. the model the lab uses, the judge's and the one the site asks: any of their files that's
#      missing downloaded and checked (models/fetch.sh current, shieldstral-1.0-3b, and d3-flash or
#      ANCHOR_LAB_ASK_MODEL)
#   6. the lab paused, so what's in progress stops at a point it goes on from
#   7. sudo bash models/install.sh: the presets and the units, with llama-server, the judge's
#      server and the asked model's each restarted only if something of its own changed
#   8. sudo bash install.sh: the binary and the units, and the harness restarted
#   9. the list of servers to test, fresh from Anchor Terminal's public API
#      Then the decision models' scores from runs on the processor in a terminal, when private/ has any
#  10. the pause lifted, if this deploy set it: one somebody set, before or during the deploy, stays
#      until its own time. Then an evaluation goes on from its checkpoint, a retest with the servers it
#      hadn't reached, and a bench from its start
# A pull, a build or an install that fails stops it there. Up to the installs the lab hasn't been
# touched, and once it's paused the pause is lifted however the deploy ends. A model that doesn't
# download or a list that doesn't come is said and passed over, since the rest doesn't need them.
# Two deploys can't run at once: the second says so and stops.
set -euo pipefail

state="${ANCHOR_LAB_STATE:-/var/lib/anchor-lab}" # the lab's state, as fetch.sh reads it

bin="${ANCHOR_LAB_BIN:-/usr/local/bin/anchor-lab}" # where install.sh puts the binary

cd "$(dirname "${BASH_SOURCE[0]}")"
. ./deploylib.sh

# ingroup says whether you're in the anchorlab group, which reads the lab's state and writes its
# inbox, and asgroup runs a command with it: as you when this login has it already, through sg when
# install.sh has only just added you (a login picks it up), and not at all otherwise.
ingroup() { getent group anchorlab | cut -d: -f4 | tr ',' '\n' | grep -qx "$(id -un)"; }
asgroup() {
    if id -nG | tr ' ' '\n' | grep -qx anchorlab; then
        "$@"
    elif ingroup; then
        sg anchorlab -c "$(printf '%q ' "$@")"
    else
        return 2
    fi
}

# find_llama prints the llama.cpp checkouts on this machine, one a line: folders called llama.cpp
# that are git clones of it, in the usual places and up to three folders down from home.
find_llama() {
    local d
    {
        find "$HOME" -maxdepth 3 -type d -name llama.cpp 2>/dev/null
        find "$(dirname "$PWD")" /opt /srv /usr/local/src -maxdepth 2 -type d -name llama.cpp 2>/dev/null
    } | sort -u | while read -r d; do
        if [ -d "$d/.git" ] && git -C "$d" remote get-url origin 2>/dev/null | grep -q 'llama\.cpp'; then echo "$d"; fi
    done
    return 0
}

# remember sets one setting in private/settings.env, so the next deploy and models/install.sh,
# which reads the file as root, find it without being told: the line replaced if it's there,
# added if not, and the file made from nothing if there isn't one.
remember() {
    local k="$1" v="$2" f=private/settings.env
    if [ -f "$f" ] && grep -q "^$k=" "$f"; then
        local tmp; tmp="$(mktemp "$f.XXXXXX")"
        awk -v k="$k" -v v="$v" 'index($0, k"=") == 1 { print k"="v; next } { print }' "$f" > "$tmp"
        chmod --reference="$f" "$tmp" && mv "$tmp" "$f"
    else
        [ -f "$f" ] || { install -m 0600 /dev/null "$f"; echo "# our own settings (private/README.md)" > "$f"; }
        printf '%s=%s\n' "$k" "$v" >> "$f"
    fi
    note "written to $f: $k=$v"
}

# lift ends the pause this deploy set, and no other: one somebody set while it ran stays.
lift() {
    local kept
    if ! kept="$(asgroup "$tool" pause -off -only "$paused" -state "$state" 2>/dev/null)"; then
        note "the pause couldn't be lifted: it ends by itself at $paused"
    elif [ -n "$kept" ]; then
        note "somebody paused the lab during the deploy, so it stays paused until ${kept#kept }"
    else
        note "the pause is lifted"
    fi
}

# sudo_now asks for the password once, and keeps sudo fresh until the deploy ends.
sudo_now() {
    say "sudo, for the installs later"
    sudo -v || die "sudo didn't take the password"
    ( while kill -0 $$ 2>/dev/null; do sudo -n -v 2>/dev/null || true; sleep 50; done ) >/dev/null 2>&1 9>&- & # without the lock: its last sleep outlives the deploy
    keeper=$!
}

# fetched downloads a model's files if any is missing. curl draws its progress on stderr, which goes
# to the terminal as it is.
fetched() { { asgroup models/fetch.sh "$1" || { [ $? = 2 ] && models/fetch.sh "$1"; }; } | notes; }

# model_files is which model files are here and checked
model_files() { { find "${MODELS:-/srv/models}" -name '*.sha256' 2>/dev/null || true; } | sort; }

# finish runs however the deploy ends: the status line off, the pause it set lifted, the deploy in
# the log, and what worked written down for the next one.
finish() {
    local r="$1"
    trap - EXIT
    quiet_ticker
    [ -z "$paused" ] || lift
    [ -z "$keeper" ] || kill "$keeper" 2>/dev/null || true
    rm -f "$keep/deploy.code.new"
    if [ "$r" = 0 ] && [ "$ok" = 1 ]; then
        step_end "done"
        log_deploy "done" "$what"
        git rev-parse HEAD > "$keep/deployed.commit"
        report "deployed $(git rev-parse --short HEAD), $what,"
    else
        local at="${step:-the start}"
        step_end failed
        log_deploy "failed at \"$at\"" "$what"
        report "failed at \"$at\""
    fi
    exit "$r"
}

main() {
    local pull=1 llama=0 full=0 plan=0
    for a in "$@"; do
        case "$a" in
            -no-pull) pull=0 ;;
            -llama) llama=1 full=1 ;;
            -full) full=1 ;;
            -plan) plan=1 pull=0 ;;
            -log) show_log; exit 0 ;;
            -times) show_times; exit 0 ;;
            -h | -help | --help) sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
            *) die "no flag $a (./deploy.sh -help)" ;;
        esac
    done
    [ "$(id -u)" != 0 ] || die "run it as yourself, not as root: it builds in your clone, and asks sudo for the installs itself"
    [ -d .git ] && [ -f install.sh ] && [ -f build.sh ] || die "run it from the clone of github.com/Anchor-Terminal/anchorlab"
    local missing=""
    for c in git go curl sha256sum; do command -v "$c" >/dev/null || missing="$missing $c"; done
    [ "$llama" = 0 ] || command -v cmake >/dev/null || missing="$missing cmake"
    [ -z "$missing" ] || die "missing:$missing. From Debian: sudo apt install git curl coreutils cmake, and sudo apt install -t trixie-backports golang-go"
    if [ -f private/settings.env ]; then set -a; . private/settings.env; set +a; fi

    # one at a time. The lock is this shell's, and the deploy that takes over after a pull has it already
    mkdir -p "$keep"
    if [ "$plan" = 0 ] && [ -z "${ANCHOR_LAB_DEPLOY_FROM:-}" ]; then
        exec 9>>"$keep/deploy.lock"
        flock -n 9 || die "a deploy is running already, so this one did nothing"
    fi
    paused="" keeper="" what="nothing to install" ok=0
    trap 'finish $?' EXIT

    # 1. the pull. old is where the clone was before it, carried over when a new deploy.sh takes over
    local old; old="${ANCHOR_LAB_DEPLOY_FROM:-$(git rev-parse HEAD)}"
    if [ "$pull" = 1 ]; then
        say "pull"
        [ "$(git symbolic-ref --short -q HEAD || true)" = main ] || die "the clone isn't on main, so nothing was pulled (git checkout main, or ./deploy.sh -no-pull)"
        [ -z "$(git status --porcelain --untracked-files=no)" ] || die "the clone has changes of its own, so nothing was pulled: $(git status --short --untracked-files=no | tr '\n' ' ')"
        git pull --ff-only --quiet origin main
        if [ "$(git rev-parse HEAD)" = "$old" ]; then
            note "already up to date, at $(git log -1 --format='%h %s')"
        else
            git log --format='%h %s' "$old..HEAD" | notes
            # the deploy that was just pulled is the one that runs
            if ! git diff --quiet "$old" HEAD -- deploy.sh deploylib.sh; then
                note "the deploy itself changed in the pull, so the new one carries on"
                step_end "done"; trap - EXIT
                ANCHOR_LAB_DEPLOY_FROM="$old" exec ./deploy.sh -no-pull "$@"
            fi
        fi
    fi

    # 2. the choice, and sudo once now when there's something to install, kept fresh while the build
    # and the downloads run, so nothing waits on it later
    say "what to install"
    local new="$keep/deploy.code.new" need="" names=""
    code_list > "$new"
    if [ "$full" = 1 ]; then
        need="models lab"; note "everything, as asked"
    elif [ ! -x "$bin" ]; then
        need="models lab"; note "everything: the lab isn't installed yet"
    elif [ ! -f "$keep/deployed.code" ]; then
        need="models lab"; note "everything: no earlier deploy is written down here to compare with"
    else
        names="$(changed "$keep/deployed.code" "$new")"
        need="$(printf '%s\n' "$names" | parts)"
        [ -z "$names" ] || note "changed since the last deploy: $(printf '%s\n' "$names" | few)"
        if ! systemctl is-active --quiet anchor-lab.service; then
            need="models lab"; note "the lab isn't running, so everything is installed again"
        fi
        case "$need" in
            "models lab") note "that's in the lab itself, so it's built and installed" ;;
            models) note "that's the model server's alone, so the lab isn't built or restarted" ;;
            *) note "nothing the lab is made of changed, so it works on and only its list is made again" ;;
        esac
    fi
    if [ "$plan" = 1 ]; then rm -f "$new"; step=""; trap - EXIT; exit 0; fi
    case "$need" in "models lab") what="the lab and the model server" ;; models) what="the model server" ;; esac
    [ -z "$need" ] || sudo_now

    # 3. the build: vet, the short tests and the binary. Nothing is installed if this fails
    if [[ "$need" == *lab* ]]; then
        say "build and test"
        watched ./build.sh
    fi

    # 4. llama.cpp, built as you in its checkout; models/install.sh -llama installs it below
    if [ "$llama" = 1 ]; then
        say "llama.cpp"
        if [ -z "${LLAMA_CPP:-}" ]; then
            # the checkout MODELS.md's steps made, wherever they were run; one, or a new clone
            local found; found="$(find_llama)"
            case "$(printf '%s' "$found" | grep -c . || true)" in
                0)
                    LLAMA_CPP="$HOME/llama.cpp"
                    [ ! -e "$LLAMA_CPP" ] || die "-llama: no llama.cpp checkout found, and $LLAMA_CPP is there but isn't one; set LLAMA_CPP in private/settings.env"
                    note "no llama.cpp checkout found, so a new one goes in $LLAMA_CPP"
                    git clone --quiet --depth 1 https://github.com/ggml-org/llama.cpp "$LLAMA_CPP"
                    ;;
                1)
                    LLAMA_CPP="$found"
                    note "found the checkout in $LLAMA_CPP"
                    ;;
                *)
                    die "-llama: more than one llama.cpp checkout ($(echo $found)); set LLAMA_CPP in private/settings.env to the one llama-server was built from"
                    ;;
            esac
            remember LLAMA_CPP "$LLAMA_CPP"
        fi
        [ -d "$LLAMA_CPP/.git" ] || die "-llama: LLAMA_CPP=$LLAMA_CPP in private/settings.env isn't a llama.cpp checkout"
        [ -w "$LLAMA_CPP/.git" ] || die "-llama: $LLAMA_CPP isn't yours to pull into (made with sudo?); sudo chown -R $(id -un): $LLAMA_CPP, then again"
        git -C "$LLAMA_CPP" pull --ff-only --quiet
        note "at $(git -C "$LLAMA_CPP" log -1 --format='%h %s')"
        [ -d "$LLAMA_CPP/build" ] || cmake -S "$LLAMA_CPP" -B "$LLAMA_CPP/build" -DGGML_VULKAN=ON -DCMAKE_BUILD_TYPE=Release >/dev/null
        cmake --build "$LLAMA_CPP/build" -j"$(nproc)" >/dev/null
        note "built"
    fi

    # 5. the model the lab uses, when one of its files is missing or changed in models.txt
    local had; had="$(model_files)"
    say "the model in use"
    if fetched current; then
        :
    else
        note "it didn't download and check (above), and the rest goes on: the lab can't use it until it does"
    fi
    # and the judge's model, which the site asks about pictures (MODELS.md, "The judge"): two
    # files, passed over in a moment once they're here and checked
    say "the judge's model"
    if fetched shieldstral-1.0-3b; then
        :
    else
        note "it didn't download and check (above), and the rest goes on: the judge isn't set up until it does"
    fi
    # and the decision model the site asks about a text (MODELS.md, "The model the site asks")
    say "the model the site asks"
    if fetched "${ANCHOR_LAB_ASK_MODEL:-d3-flash}"; then
        :
    else
        note "it didn't download and check (above), and the rest goes on: the site's questions get no answer until it does"
    fi

    if [ -z "$need" ] && [ "$(model_files)" != "$had" ]; then
        need="models" what="the model server"; note "a model came, so the model server is set up for it"
        sudo_now
    fi

    # 6. the pause: what's in progress stops where it can go on from, before anything restarts
    local installed=0 already="" lab=./anchor-lab
    [[ "$need" == *lab* ]] || lab="$bin" # nothing was built, so the installed one is asked
    tool="$lab"
    [ -x "$bin" ] && [ -n "$need" ] && installed=1
    if [ "$installed" = 1 ]; then
        say "pause the lab"
        if ! ingroup; then
            note "you aren't in the anchorlab group, so it isn't paused: the restart below stops it cleanly"
        else
            # one step, so a pause somebody set is never read wrong and written over
            local pause; pause="$(asgroup "$lab" pause -unless-paused -for 30m -state "$state" || true)"
            case "$pause" in
                "kept "*) already="${pause#kept }"; note "it was paused already, until $already, and stays paused after the deploy" ;;
                "set "*) paused="${pause#set }" ;;
                *) note "it couldn't be paused (above): the restart below stops it cleanly" ;;
            esac
            if [ -n "$paused" ]; then
                if systemctl is-active --quiet anchor-lab.service; then
                    # the harness writes harness.paused once it's holding, within seconds of the pause
                    local since seen=0
                    since="$(date -u +%FT%T)"
                    for _ in $(seq 1 30); do
                        if asgroup awk -v s="$since" 'index($0, "\"ev\":\"harness.paused\"") && match($0, /"t":"[^"]*"/) && substr($0, RSTART + 5, 19) >= s { found = 1 } END { exit !found }' "$state/events/$(date -u +%F).ndjson" 2>/dev/null; then
                            seen=1; break
                        fi
                        sleep 2
                    done
                    if [ "$seen" = 1 ]; then
                        note "paused: what was in progress stopped where it goes on from"
                    else
                        note "it didn't say it was holding within a minute; the restart below stops it cleanly anyway"
                    fi
                fi
            fi
        fi
    fi

    # 7. llama-server's presets and unit, and llama.cpp with -llama
    local mi=()
    [ "$llama" = 0 ] || mi=(-llama)
    [ -z "$need" ] || say "the model server"
    if [ -z "$need" ]; then
        :
    elif [ "$llama" = 1 ] || command -v llama-server >/dev/null || [ -x /usr/local/bin/llama-server ]; then
        watched sudo bash models/install.sh "${mi[@]}" || die "models/install.sh failed (above), so the lab wasn't installed"
    else
        note "no llama-server on this machine yet, so its presets wait (MODELS.md, \"llama.cpp\")"
    fi

    # 8. the harness: the binary and the units, and a restart
    if [[ "$need" == *lab* ]]; then
        say "the lab"
        watched sudo bash install.sh || die "install.sh failed (above)"
    fi

    # 9. the list of servers to test, from Anchor Terminal's public API
    say "the list of servers to test"
    if ! ingroup; then
        note "you aren't in the anchorlab group, which install.sh should have put you in, so there's no new list"
    elif ! watched asgroup "$lab" targets -inbox "$state"; then
        note "it didn't come, and the list the lab had stays"
    fi

    # a decision model's run on the processor, made in a terminal here, for the admin page: its scores
    # come from the answers it left, and nothing is loaded (anchor-lab decide -kept)
    if ingroup && [ -d private/decide/ask ]; then
        say "the decision models on the processor"
        watched asgroup "$lab" decide -kept -state "$state" || note "their scores couldn't be kept (above), and the rest goes on"
    fi

    # what's installed is what the next deploy compares with. The pause comes off in finish, however
    # this ends
    mv -f "$new" "$keep/deployed.code"
    ok=1
    say "done"
    note "$("$lab" version)$( [ "$(git rev-parse HEAD)" = "$old" ] || echo ", $(git rev-list --count "$old..HEAD") commits newer than before")"
    if [ -n "$paused" ]; then
        note "once the pause is lifted the lab goes on within 30 seconds: an evaluation from its checkpoint, a retest with what it hadn't reached, a bench from its start"
    elif [ -n "$already" ]; then
        note "the lab is still paused until $already, as it was before the deploy (anchor-lab pause -off to go on now)"
    fi
    if [ -r "$state/inbox" ]; then
        note "how it goes: anchor-lab status -watch"
    else
        note "log in again, and anchor-lab status shows how it goes, with no sudo"
    fi
}

main "$@"
