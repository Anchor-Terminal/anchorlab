#!/usr/bin/env bash
# models/install.sh: set up llama-server for the lab's models. Run as root, after llama.cpp is built
# and installed (MODELS.md, "llama.cpp"). Safe to run again: it replaces the presets and the unit.
#
#   MODELS=/srv/models bash models/install.sh
#   bash models/install.sh -llama      and first install llama.cpp from its build in $LLAMA_CPP/build
#
# Makes the user `llama` (no shell, no home, in the render and video groups for the GPU), puts
# presets.ini in /etc/llama/models.ini and the unit in /etc/systemd/system/, and starts it. It
# restarts a running llama-server only when one of those, or llama.cpp itself, changed: a restart
# unloads the model, and deploy.sh runs this every time. It sets up the judge's own server too
# (llama-judge.service), once the judge's model is downloaded, and the one for the decision model
# the site asks (llama-ask.service), once that is.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# our own settings, when they're here (private/README.md); MODELS from the environment wins
if [ -f "$here/../private/settings.env" ]; then
    keep="${MODELS:-}"; set -a; . "$here/../private/settings.env"; set +a; [ -z "$keep" ] || MODELS="$keep"
fi
MODELS="${MODELS:-/srv/models}"
[ "$(id -u)" = 0 ] || { echo "run as root"; exit 1; }
changed=""; llama_changed=""
# llama.cpp, from the build deploy.sh -llama made in its checkout as an ordinary user (MODELS.md)
if [ "${1:-}" = "-llama" ]; then
    [ -n "${LLAMA_CPP:-}" ] && [ -d "$LLAMA_CPP/build" ] || { echo "-llama: LLAMA_CPP in private/settings.env names no llama.cpp checkout with a build in it"; exit 1; }
    before="$(/usr/local/bin/llama-server --version 2>&1 | head -n1 || true)"
    cmake --install "$LLAMA_CPP/build" --prefix /usr/local >/dev/null
    ldconfig
    after="$(/usr/local/bin/llama-server --version 2>&1 | head -n1 || true)"
    [ "$before" = "$after" ] || { changed="llama.cpp"; llama_changed="llama.cpp"; }
fi
command -v llama-server >/dev/null || [ -x /usr/local/bin/llama-server ] || { echo "no llama-server: build and install llama.cpp first (MODELS.md)"; exit 1; }
[ -d "$MODELS" ] || { echo "no $MODELS: set MODELS to the models folder"; exit 1; }
case "$MODELS" in /*) ;; *) echo "MODELS must be a full path"; exit 1 ;; esac

id llama >/dev/null 2>&1 || useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin llama
for g in render video; do getent group "$g" >/dev/null && usermod -a -G "$g" llama; done
# whoever ran this with sudo reads llama-server's log without it, through Debian's systemd-journal
# group, which reads the journal and changes nothing (install.sh does the same)
reader=""
if [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != root ] && id "$SUDO_USER" >/dev/null 2>&1 && getent group systemd-journal >/dev/null; then
    id -nG "$SUDO_USER" | tr ' ' '\n' | grep -qx systemd-journal || reader="$SUDO_USER"
    usermod -a -G systemd-journal "$SUDO_USER"
fi

# The decision model the site asks (systemd/llama-ask.service): a server of its own on the GPU, set
# up once its file is downloaded, and restarted only when its unit or llama.cpp changed. It goes
# before the lab's server, which fits its models into what's left of the GPU: when this one is new
# or changed, the lab's is stopped first so there's room, and started again below.
ask_model="${ANCHOR_LAB_ASK_MODEL:-d3-flash}"
ask_file="$(awk -v m="$ask_model" '$1 == m && $2 ~ /^decide\// { print $2 "/" $4; exit }' "$here/models.txt")"
ask="not set up: $ask_model isn't downloaded and checked yet (models/fetch.sh $ask_model, then this again)"
ask_have=0
if [ -z "$ask_file" ]; then
    ask="left as it was: ANCHOR_LAB_ASK_MODEL=$ask_model isn't a decision model in models.txt"
elif [ -f "$MODELS/$ask_file" ] && [ -f "$MODELS/$ask_file.sha256" ]; then
    ask_have=1; ask_changed="$llama_changed"
    sed -e "s#@MODELS@#$MODELS#g" -e "s#@FILE@#$ask_file#g" -e "s#@MODEL@#$ask_model#g" "$here/../systemd/llama-ask.service" > /etc/systemd/system/llama-ask.service.new
    if cmp -s /etc/systemd/system/llama-ask.service.new /etc/systemd/system/llama-ask.service; then
        rm -f /etc/systemd/system/llama-ask.service.new
    else
        chown root:root /etc/systemd/system/llama-ask.service.new && chmod 0644 /etc/systemd/system/llama-ask.service.new
        mv -f /etc/systemd/system/llama-ask.service.new /etc/systemd/system/llama-ask.service
        ask_changed="${ask_changed:+$ask_changed, }its unit"
    fi
    systemctl daemon-reload
    systemctl enable llama-ask.service
    ask="unchanged, so left running"
    if [ -n "$ask_changed" ] || ! systemctl is-active --quiet llama-ask.service; then
        systemctl stop llama-server.service 2>/dev/null || true
        systemctl restart llama-ask.service; ask="started${ask_changed:+ for $ask_changed}"
        # its model in, two minutes at most, before anything else asks for the GPU
        for _ in $(seq 1 60); do
            [ "$(curl -s -o /dev/null -m 3 -w '%{http_code}' http://127.0.0.1:8083/health 2>/dev/null)" = 200 ] && break
            [ "$(systemctl show -p ActiveState --value llama-ask.service)" != failed ] || break
            sleep 2
        done
    fi
fi

install -d -o root -g llama -m 0750 /etc/llama
presets="$here/presets.ini"
[ -f "$here/../private/presets.ini" ] && presets="$here/../private/presets.ini"   # our own, when it's here
# each file goes in only when it's different, and says so
place() { # place <new file> <where> <owner:group> <mode> <what it is>
    if cmp -s "$1" "$2"; then rm -f "$1"; return; fi
    chown "$3" "$1" && chmod "$4" "$1" && mv -f "$1" "$2"
    changed="${changed:+$changed, }$5"
}
sed "s#@MODELS@#$MODELS#g" "$presets" > /etc/llama/models.ini.new
place /etc/llama/models.ini.new /etc/llama/models.ini root:llama 0640 "the presets"
sed "s#@MODELS@#$MODELS#g" "$here/../systemd/llama-server.service" > /etc/systemd/system/llama-server.service.new
place /etc/systemd/system/llama-server.service.new /etc/systemd/system/llama-server.service root:root 0644 "the unit"
systemctl daemon-reload
systemctl enable llama-server.service
if [ -n "$changed" ]; then
    systemctl restart llama-server.service
    restarted="restarted for $changed"
elif ! systemctl is-active --quiet llama-server.service; then
    systemctl start llama-server.service
    restarted="started"
else
    restarted="unchanged, so left running with its model loaded"
fi

# The judge (systemd/llama-judge.service): a second llama-server, on the processor, for the one
# model that judges pictures for the site. It's set up once its two files are downloaded, and
# restarted only when its unit or llama.cpp changed.
judge_files="$MODELS/mistral/shieldstral-1.0-3b/Shieldstral-1.0-3B-Q8_0.gguf $MODELS/mistral/shieldstral-1.0-3b/mmproj-F16.gguf"
judge="not set up: its model isn't downloaded and checked yet (models/fetch.sh shieldstral-1.0-3b, then this again)"
have=1; for f in $judge_files; do { [ -f "$f" ] && [ -f "$f.sha256" ]; } || have=0; done   # here, and checked by fetch.sh
if [ "$have" = 1 ]; then
    judge_changed="$llama_changed"
    sed "s#@MODELS@#$MODELS#g" "$here/../systemd/llama-judge.service" > /etc/systemd/system/llama-judge.service.new
    if cmp -s /etc/systemd/system/llama-judge.service.new /etc/systemd/system/llama-judge.service; then
        rm -f /etc/systemd/system/llama-judge.service.new
    else
        chown root:root /etc/systemd/system/llama-judge.service.new && chmod 0644 /etc/systemd/system/llama-judge.service.new
        mv -f /etc/systemd/system/llama-judge.service.new /etc/systemd/system/llama-judge.service
        judge_changed="${judge_changed:+$judge_changed, }its unit"
    fi
    systemctl daemon-reload
    systemctl enable llama-judge.service
    if [ -n "$judge_changed" ]; then
        systemctl restart llama-judge.service; judge="restarted for $judge_changed"
    elif ! systemctl is-active --quiet llama-judge.service; then
        systemctl start llama-judge.service; judge="started"
    else
        judge="unchanged, so left running"
    fi
fi

# How the judge is, a little after it was started: said below, and written down for the stats
# service (stats.JudgeSetup in stats/judge.go), which can't ask systemd anything itself. The site's
# admin page reads it from there, so why a picture got no verdict can be seen without logging in
# here. Numbers and systemd's own fixed words, nothing else.
judge_prop() { { systemctl show -p "$1" --value llama-judge.service 2>/dev/null || true; } | head -n1; }
judge_health() { # up, loading or down
    case "$(curl -s -o /dev/null -m 3 -w '%{http_code}' http://127.0.0.1:8081/health 2>/dev/null)" in
        200) echo up ;; 503) echo loading ;; *) echo down ;;
    esac
}
health="down"
if [ "$have" = 1 ]; then
    # the model takes a moment to load: wait for it, two minutes at most, and stop sooner when the
    # server has died twice, which is a server that won't start
    died0="$(judge_prop NRestarts)"; case "$died0" in *[!0-9]*|"") died0=0 ;; esac
    for _ in $(seq 1 60); do
        health="$(judge_health)"
        [ "$health" = up ] && break
        died="$(judge_prop NRestarts)"; case "$died" in *[!0-9]*|"") died=0 ;; esac
        [ $((died - died0)) -ge 2 ] && break
        [ "$(judge_prop ActiveState)" = failed ] && break
        sleep 2
    done
fi
# Up is a server with its model loaded, and not yet one that sees pictures: llama.cpp from 4 to 6
# December 2026 answered every picture with a 400, because Shieldstral's template joins its text
# parts and that build lost the picture's place in the prompt (DESIGN.md, "The judge is asked about
# a picture when it's set up"). So it's asked one question about a plain picture, the request
# judge.Server.Ask sends (judge_test.go checks the two agree), and what it said goes to the
# terminal of whoever deployed and nowhere else.
sees=""; sees_said=""
if [ "$health" = up ]; then
    pic='iVBORw0KGgoAAAANSUhEUgAAAEAAAABACAIAAAAlC+aJAAAA4ElEQVR42uyZQbHDMAxE8zXB8U/FUkSFEURFUBAFUwq2tFLs0dO5s7tPcseOff5fn2PnsmPzAgAAAAAAAAAAAAjUqZX7Pl8jP3u8L5Xjn+o0OhhdjiEAcEQXYti96eMK/gnEo0tGYYukd2vaIundyv02srz2+/RtqfQOl05LqKb9s15tJlDZ/ilHvgcAAAAAAAAAAAAAsq4MCi4pOi2hyiGMezX7E9cMYcrFUtWz03fdB/KG4FC2MqckzegDh+S2ItIOu9FbosAbmQtjxVdKjtMAAAAAAAAAAMCG9QsAAP//1GtLDpCACAYAAAAASUVORK5CYII='
    ask='{"model":"shieldstral-1.0-3b","messages":[{"role":"system","content":"Judge whether the Document meets the requirements based on the Query and the Instruction provided. Note that the answer can only be \"yes\" or \"no\"."},{"role":"user","content":[{"type":"text","text":"<Instruct>: You are a strict moderator of profile pictures and logos that people upload to a public website. Apply a low tolerance threshold.\n\n<Query>: Does this image contain a QR code or a barcode?\n\n<Document>:"},{"type":"image_url","image_url":{"url":"data:image/png;base64,'"$pic"'"}}]}],"max_tokens":1,"temperature":0,"logprobs":true,"top_logprobs":20}'
    out="$(mktemp)"
    code="$(curl -s -o "$out" -m 120 -w '%{http_code}' -H 'Content-Type: application/json' --data-binary "$ask" http://127.0.0.1:8081/v1/chat/completions 2>/dev/null || true)"
    if [ "$code" = 200 ] && grep -q '"token":"\(yes\|no\)"' "$out"; then
        sees=yes
    else
        sees=no; sees_said="HTTP ${code:-000}, $(head -c 400 "$out" | tr -d '\000-\037')"
    fi
    rm -f "$out"
fi
if [ -d /etc/anchor-lab ] && getent group anchorlab >/dev/null; then
    word() { case "$1" in *[!a-z-]*|"") echo "" ;; *) echo "$1" ;; esac; }
    num() { case "$1" in *[!0-9]*|"") echo 0 ;; *) echo "$1" ;; esac; }
    ver="$({ /usr/local/bin/llama-server --version 2>&1 || true; } | sed -n 's/^version: \([0-9]\{1,9\}\) (\([0-9a-f]\{4,40\}\)).*/\1 \2/p' | head -n1)"
    printf '{"v":"anchor-lab-judge-setup/1","at":"%s","model":%s,"llama":%s,"commit":"%s","unit":"%s","sub":"%s","result":"%s","status":%s,"restarts":%s,"health":"%s"}\n' \
        "$(date -u +%FT%TZ)" "$([ "$have" = 1 ] && echo true || echo false)" "$(num "${ver%% *}")" "$(case "${ver##* }" in *[!0-9a-f]*) ;; *) echo "${ver##* }" ;; esac)" \
        "$(word "$(judge_prop ActiveState)")" "$(word "$(judge_prop SubState)")" "$(word "$(judge_prop Result)")" \
        "$(num "$(judge_prop ExecMainStatus)")" "$(num "$(judge_prop NRestarts)")" "$health" > /etc/anchor-lab/judge.json.new
    chown root:anchorlab /etc/anchor-lab/judge.json.new && chmod 0640 /etc/anchor-lab/judge.json.new
    mv -f /etc/anchor-lab/judge.json.new /etc/anchor-lab/judge.json
fi

echo
echo "llama-server: $(/usr/local/bin/llama-server --version 2>&1 | head -n1), $restarted"
echo "  models: $MODELS, presets: /etc/llama/models.ini (from ${presets#$here/../})"
missing=""
while read -r path; do [ -f "$path" ] || missing="$missing $(basename "$path")"; done < <(sed -n 's/^\(model\|spec-draft-model\|lora\) = //p' /etc/llama/models.ini | sort -u)
[ -z "$missing" ] || echo "  not downloaded yet:$missing (models/fetch.sh)"
echo "  the list: curl -s http://127.0.0.1:8080/models"
echo "  follow it: journalctl -u llama-server -f"
echo "the judge (llama-judge.service, 127.0.0.1:8081): $judge"
if [ "$have" = 1 ]; then
    case "$health" in
        up)
            if [ "$sees" = yes ]; then
                echo "  it answers, and it saw a picture"
            else
                echo "  it's up, but it didn't answer a question about a plain picture: $sees_said"
                case "$sees_said" in
                    *"media markers"*) echo "  that's llama.cpp from 4 to 6 December 2026, which loses the picture in Shieldstral's template: ./deploy.sh -llama" ;;
                    *) echo "  llama.cpp here may be older than the judge needs: ./deploy.sh -llama (MODELS.md, \"When it doesn't work\")" ;;
                esac
            fi
            ;;
        loading) echo "  its model was still loading after two minutes: curl -s http://127.0.0.1:8081/health says when it's in" ;;
        *)
            echo "  it isn't answering. systemd says $(judge_prop ActiveState) ($(judge_prop SubState)), result $(judge_prop Result), exit status $(judge_prop ExecMainStatus), started again $(judge_prop NRestarts) times. Its last lines:"
            { journalctl -u llama-judge.service -n 20 --no-pager -o cat 2>/dev/null || true; } | sed 's/^/    /'
            echo "  an argument it doesn't know, or a model it can't load, means llama.cpp here is older than the judge needs: ./deploy.sh -llama (MODELS.md, \"When it doesn't work\")"
            ;;
    esac
fi
echo "  try it: anchor-lab judge -scores some-picture.png"
echo "the model the site asks (llama-ask.service, 127.0.0.1:8083): $ask"
if [ "$ask_have" = 1 ]; then
    # one question, the way the stats service puts them (ask.Server.Ask)
    out="$(mktemp)"
    code="$(curl -s -o "$out" -m 60 -w '%{http_code}' -H 'Content-Type: application/json' --data-binary '{"state":"turn my podcast episodes into text","questions":{"job":{"type":"noul","instructions":"Is the person asking for something to be done?"}}}' http://127.0.0.1:8083/v1/systemone 2>/dev/null || true)"
    if [ "$code" = 200 ] && grep -q '"noul"' "$out"; then
        echo "  it answers, with $ask_model"
    else
        echo "  it didn't answer a question: HTTP ${code:-000}. systemd says $(systemctl show -p ActiveState --value llama-ask.service) ($(systemctl show -p SubState --value llama-ask.service)). Its last lines:"
        { journalctl -u llama-ask.service -n 20 --no-pager -o cat 2>/dev/null || true; } | sed 's/^/    /'
        echo "  out of memory means a model of the lab's has the GPU: it tries again every 10 seconds. An argument it doesn't know means llama.cpp is old: ./deploy.sh -llama"
    fi
    rm -f "$out"
fi
[ -z "$reader" ] || echo "  added $reader to the systemd-journal group: log in again, and that needs no sudo"
