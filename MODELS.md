# Running the models

How the lab runs its models: llama.cpp on Debian 13, on an AMD Ryzen AI Max+ 395 (Strix Halo) with
128 GB of unified memory, through Vulkan. One `llama-server` in router mode serves all of them on
`127.0.0.1:8080`, where the harness expects it, and loads whichever one a request names. So
`anchor-lab bench -model gpt-oss-120b` and then `-model gemma-4-31b` just work, one after the
other, with nothing restarted.

The models are the ones [Anchor Terminal's calculator](https://www.anchorterminal.com/open-weights/calculator/)
picks for that machine with llama.cpp, for agents and tool calling.

| Name (what the harness asks for) | Model | Build | File | Calculator's estimate |
| --- | --- | --- | --- | --- |
| `qwen3.8-27b` | [Qwen3.8-27B](https://www.anchorterminal.com/tools/qwen3-8-27b) | Q8_0, ggml-org | 28.6 GB | the calculator's pick |
| `qwen3.5-122b-a10b` | [Qwen3.5-122B-A10B](https://www.anchorterminal.com/tools/qwen3-5-122b-a10b) | Q4_K_M, LM Studio community, 2 files | 74.2 GB | ~27.0 tokens/s |
| `gemma-4-31b` | [Gemma 4 31B IT](https://www.anchorterminal.com/tools/gemma-4-31b-it) | Q4_0 QAT, Google | 17.7 GB | ~8.3 tokens/s |
| `gemma-4-26b-a4b` | [Gemma 4 26B A4B IT](https://www.anchorterminal.com/tools/gemma-4-26b-a4b-it) | Q4_0 QAT, Google | 14.4 GB | ~58.1 tokens/s |
| `glm-4.7-flash` | [GLM-4.7-Flash](https://www.anchorterminal.com/tools/glm-4-7-flash) | Q8_0, ggml-org | 31.8 GB | ~52.3 tokens/s |
| `qwen3.6-35b-a3b` | [Qwen3.6-35B-A3B](https://www.anchorterminal.com/tools/qwen3-6-35b-a3b) | Q8_0, ggml-org | 36.9 GB | ~51.7 tokens/s |
| `qwen4-35b-a3b` | [Qwen4-35B-A3B](https://www.anchorterminal.com/tools/qwen4-35b-a3b) | Q8_0, ggml-org, 3 files | 49.0 GB | not estimated yet |
| `gpt-oss-120b` | [gpt-oss-120b](https://www.anchorterminal.com/tools/gpt-oss-120b) | MXFP4, ggml-org | 63.4 GB | ~58.3 tokens/s |
| `qwen3.8-flash-next` | [Qwen3.8-Flash-Next](https://www.anchorterminal.com/tools/qwen3-8-flash-next) | IQ3_XXS, ISTA-DASLab, 2 files | 75.8 GB | not estimated yet |
| `nemotron-3-super-120b-a12b` | [Nemotron 3 Super 120B A12B](https://www.anchorterminal.com/tools/nemotron-3-super-120b-a12b) | UD-Q4_K_S, unsloth, 3 files | 79.0 GB | not estimated yet |
| `qwen3.5-9b` | [Qwen3.5-9B](https://www.anchorterminal.com/tools/qwen3-5-9b) | Q8_0, lmstudio-community | 9.5 GB | not estimated yet |
| `qwen3.5-4b` | [Qwen3.5-4B](https://www.anchorterminal.com/tools/qwen3-5-4b) | Q8_0, lmstudio-community | 4.5 GB | not estimated yet |
| `gemma-4-12b` | [Gemma 4 12B IT](https://www.anchorterminal.com/tools/gemma-4-12b-it) | Q4_0 QAT, Google | 7.0 GB | not estimated yet |
| `gpt-oss-20b` | [gpt-oss-20b](https://www.anchorterminal.com/tools/gpt-oss-20b) | MXFP4, ggml-org | 12.1 GB | not estimated yet |
| `glm-4.5-air` | [GLM-4.5-Air](https://www.anchorterminal.com/tools/glm-4-5-air) | Q4_K_M, ggml-org, 2 files | 63.6 GB | not estimated yet |
| `nemotron-3-nano-30b-a3b` | [Nemotron 3 Nano 30B A3B](https://www.anchorterminal.com/tools/nemotron-3-nano-30b-a3b) | Q8_0, ggml-org | 33.6 GB | not estimated yet |
| `qwen3-coder-next` | [Qwen3-Coder-Next](https://www.anchorterminal.com/tools/qwen3-coder-next) | Q4_K_M, Qwen, 4 files | 48.4 GB | not estimated yet |
| `qwen3-30b-a3b-instruct-2507` | [Qwen3-30B-A3B-Instruct-2507](https://www.anchorterminal.com/tools/qwen3-30b-a3b-instruct-2507) | Q4_K_M, lmstudio-community | 18.6 GB | not estimated yet |
| `qwen3-coder-30b-a3b` | [Qwen3-Coder-30B-A3B-Instruct](https://www.anchorterminal.com/tools/qwen3-coder-30b-a3b-instruct) | Q4_K_M, lmstudio-community | 18.6 GB | not estimated yet |
| `nemotron-3.5-lightning-30b-a3b` | [Nemotron 3.5 Lightning 30B A3B](https://www.anchorterminal.com/tools/nemotron-3-5-lightning-30b-a3b) | Q4_K_M, lmstudio-community | 24.5 GB | not estimated yet |
| `laguna-s-2.1` | [Laguna S 2.1](https://www.anchorterminal.com/tools/laguna-s-2-1) | UD-Q4_K_M, unsloth, 3 files | 73.1 GB | not estimated yet |
| `ornith-1.5-122b` | [Ornith-1.5-122B](https://www.anchorterminal.com/tools/ornith-1-5-122b) | Q4_K_M, ornith-ai | 75.8 GB | not estimated yet |
| `occamy-1.0` | [occamy-1.0](https://www.anchorterminal.com/tools/occamy-1-0) | Q8_0, Accio-Lab | 36.9 GB | not estimated yet |
| `swift-1.5-qwen3.8-27b` | [Swift 1.5 Qwen3.8-27B](https://www.anchorterminal.com/tools/swift-1-5-qwen3-8-27b) | Q4_K_M, ukisai | 17.4 GB | not estimated yet |
| `granite-4.2-30b` | [Granite 4.2 30B](https://www.anchorterminal.com/tools/granite-4-2-30b) | Q8_0, ibm-granite | 31.1 GB | not estimated yet |
| `devstral-small-2` | [Devstral Small 2](https://www.anchorterminal.com/tools/devstral-small-2) | Q8_0, ggml-org | 25.1 GB | not estimated yet |
| `laguna-xs-2.1` | [Laguna XS 2.1](https://www.anchorterminal.com/tools/laguna-xs-2-1) | Q4_K_M, poolside | 20.3 GB | not estimated yet |
| `apodex-1.1-mini` | [Apodex-1.1-mini](https://www.anchorterminal.com/tools/apodex-1-1-mini) | Q4_K_M, apodex | 21.7 GB | not estimated yet |
| `north-mini-code-1.0` | [North Mini Code 1.0](https://www.anchorterminal.com/tools/north-mini-code-1-0) | Q8_0, unsloth | 32.4 GB | not estimated yet |
| `muse-glimmer-30b` | [Muse Glimmer 30B](https://www.anchorterminal.com/tools/muse-glimmer-30b) | Q4_K_XL, meta-models | 19.7 GB | not estimated yet |
| `lfm3-1.7b` | [LFM3-1.7B](https://www.anchorterminal.com/tools/lfm3-1-7b) | Q8_0, LiquidAI | 1.8 GB | not estimated yet |
| `inkling-2-mini` | [Inkling 2 Mini](https://www.anchorterminal.com/tools/inkling-2-mini) | Q8_0, ggml-org | 27.8 GB | not estimated yet |

About 1.10 TB together, 32 models: the calculator's picks for agents and tool calling, and the newer agent models it can't score yet, for the evaluation to (README.md, "The evaluation"). The estimates are the calculator's, for one stream, from the machine's
memory bandwidth (256 GB/s) and the gigabytes read for each token. They aren't measurements; the
bench and the lab's own runs are. The calculator lists Q4_K_M for both Gemma models; Google
publishes quantisation-aware trained Q4_0 builds, made to be run at 4 bits, and those are what's
here. The calculator's GB figures include room for the runtime and a context, so they're larger
than the files.

Exact files, sizes and SHA-256s are in `models/models.txt`.

## 1. The GPU

The box needs the GPU to have most of the memory, and a recent Mesa for its Vulkan driver (RADV).

- **Kernel parameters**, in `GRUB_CMDLINE_LINUX_DEFAULT` in `/etc/default/grub`, then
  `update-grub` and a reboot. This gives the GPU about 100 GB of GTT:

  ```
  amdgpu.gttsize=102400 ttm.pages_limit=26214400 ttm.page_pool_size=26214400
  ```

- **Firmware and a kernel that knows the chip.** Debian 13's backports kernel and
  `firmware-amd-graphics`:

  ```
  apt install -t trixie-backports linux-image-amd64 firmware-amd-graphics
  ```

- **Mesa from backports**, which is 26.1 where trixie has 25.0:

  ```
  apt install -t trixie-backports mesa-vulkan-drivers vulkan-tools
  vulkaninfo --summary        # a device named AMD Radeon ... (RADV ...)
  ```

## 2. llama.cpp

Debian packages llama.cpp only in testing and unstable, and router mode, the presets and the newest
models all need a recent build, so it's built from source with Vulkan. It's the one program on the
box that isn't Debian's (DESIGN.md, "Debian first"), and it's built with Debian's compiler against
Debian's libraries:

```
apt install build-essential cmake git libssl-dev libvulkan-dev glslc spirv-headers
git clone --depth 1 https://github.com/ggml-org/llama.cpp
cd llama.cpp
cmake -B build -DGGML_VULKAN=ON -DCMAKE_BUILD_TYPE=Release
cmake --build build -j"$(nproc)"
cmake --install build --prefix /usr/local
ldconfig
llama-server --list-devices    # Vulkan0: AMD Radeon ... with about 100 GB
```

To update later: `./deploy.sh -llama` from the anchorlab clone. It uses the checkout named by
`LLAMA_CPP` in `private/settings.env`; when that's empty it looks for the one these steps made (a
clone of llama.cpp up to three folders down from home, beside the anchorlab clone, or in `/opt`,
`/srv` or `/usr/local/src`), or clones one to `~/llama.cpp`, and writes the path there. It pulls and builds llama.cpp as you, installs the build
(`models/install.sh -llama`, as root) and restarts llama-server if the version changed, with the lab
paused around it. By hand: `git pull`, the two `cmake --build` and `--install` lines again, and
`systemctl restart llama-server`.

## 3. The models

The models folder is `/srv/models` unless `MODELS` says otherwise, laid out by maker and model
(`/srv/models/openai/gpt-oss-120b/`). It wants its own volume: these files are big, and a full
`/var` takes a machine down.

```
models/fetch.sh list            # the list, and which are here
models/fetch.sh gpt-oss-120b    # one model
models/fetch.sh all             # all 30, about 1.02 TB
models/fetch.sh remove qwen3.5-4b       # delete a model's files (not the one the lab uses)
models/fetch.sh swap gpt-oss-120b qwen3.8-flash-next   # download, switch the lab, delete the old
models/fetch.sh decide          # the decision models, about 32 GB (section 9)
models/fetch.sh prune           # delete files no line of models.txt names
```

`swap` downloads and checks the new model first and switches nothing if that fails; it switches the
lab only if the old model was the one in use, then deletes the old files. `remove` refuses the model
the lab uses. A model taken out of `models.txt` in a pull request leaves its files behind until
`prune`. A model added to the list needs its preset in place before the lab can use it:
`./deploy.sh` puts it there (it runs `sudo bash models/install.sh`, the one thing here that's
root's), and downloads the model the lab uses if any of its files is missing (`models/fetch.sh
current`).

Run it from the clone of this repository on the box. Each file is checked against its SHA-256 from
`models/models.txt` once it's down. A download that
stops picks up where it stopped. A file that fails the check isn't used, and the script says which.
Run it as a user that can write the models folder; nothing in it needs root.

## 4. The server

```
sudo MODELS=/srv/models bash models/install.sh
```

It makes the user `llama` (no shell, in the `render` and `video` groups for the GPU), puts
`models/presets.ini` in `/etc/llama/models.ini`, and starts `llama-server.service`: router mode,
`127.0.0.1:8080`, one model loaded at a time (`--models-max 1`), the models folder read-only, and no
network but this machine. It never downloads anything; `fetch.sh` does that first.

```
curl -s http://127.0.0.1:8080/models | head -c 600     # the names
curl -s http://127.0.0.1:8080/v1/chat/completions -H 'Content-Type: application/json' \
  -d '{"model":"gemma-4-26b-a4b","messages":[{"role":"user","content":"Say hello in five words."}]}'
journalctl -u llama-server -f
```

The first request for a model loads it, which takes from a few seconds to a minute or so for the
63 GB of gpt-oss-120b. Asking for a different model unloads the one before.

## 5. The settings, model by model

`models/presets.ini` holds them. Everything has one slot (one conversation at a time) but the model the
lab tests servers with, below, all layers on the GPU, and an 8,192-token cap on thinking. The cap is there
because thinking counts against the harness's 16,384-token reply: without it, a model that thinks
at length runs out before it writes the program. Raise both together, `-max-tokens` on the harness
and `reasoning-budget` here. They were 4,096 and 2,048 until 22 November 2026.

**The context.** Until 22 November 2026 every model had 65,536 tokens (`c = 65536`). Now no
context is set, and llama.cpp gives each model the largest one the GPU has room for when it loads
it, up to what the model was trained with (`--fit`, which is on unless turned off). `fit-ctx =
65536` is the least it may give, so no model has less than it had, and `fit-target = 4096` leaves
4 GB of the GPU free. A model that leaves room gets a long context and one that fills the GPU
keeps what it had, without anyone working out which is which.

The harness asks the server what context a model got, by name, when a run starts (llama.cpp's
`GET /props?model=<name>`, which also loads the model), and uses up to 131,072 tokens of it. The
ceiling is `ANCHOR_LAB_CONTEXT` in `/etc/anchor-lab/env`, and it's there so one long task on a
model that was given a million tokens doesn't take minutes a reply. A conversation that would
outgrow what the harness uses is sent with its oldest tool output cut short. The context a run
had is in its journal (`model.context`), and `anchor-lab model` shows it for the model that's
loaded:

```
anchor-lab model          # ... * qwen3.8-27b   loaded, a context of 262144 tokens
```

To pin one model, give its section a `c` line: `c = 65536` if it won't load with what llama.cpp
chose (the journal says `model.unloaded`, and `journalctl -u llama-server` says why), or `c =
131072` to stop a small model taking most of the GPU for a context the harness won't use. Not `c =
0`, which asks for the whole trained context whether it fits or not. This hasn't run on the box
yet: the first `anchor-lab model` after an install is the check that it does what it says.

**Several at once.** `qwen3.8-flash-next` has `np = 4` and `kv-unified = true`: four conversations at once, out
of one context. Without the second line llama.cpp gives each slot a quarter of the context for good, and an
evaluation, which runs alone, would have a quarter too. The harness asks the server how many slots there are,
and once a week, or for another model or build, it measures how much they all write together with one, two,
three and four going, which takes a few minutes. It runs as many tests at once as that says, each with an equal share of
the context and never under 49,152 tokens. `anchor-lab status` shows the measurement, `-lanes` on `anchor-lab run`
sets the number by hand, and `-lanes 1` is one at a time. To let another model do it, give its section the same
two lines. If a model won't load with them, take them out: nothing else depends on them.

Sampling is each publisher's own recommendation, from their model card. The harness sends no
temperature of its own unless `ANCHOR_LAB_TEMPERATURE` is set, so these apply.

| Name | temperature | top_p | top_k | min_p | presence_penalty | Thinking |
| --- | --- | --- | --- | --- | --- | --- |
| `qwen3.8-27b` | 1.0 | 0.95 | 20 | 0 | 0 | on; `reasoning-effort = medium` (its default, xhigh, is too long for a lab reply) |
| `qwen3.5-122b-a10b` | 1.0 | 0.95 | 20 | 0 | 1.5 | on by default |
| `gemma-4-31b` | 1.0 | 0.95 | 64 | 0 | | off unless asked for |
| `gemma-4-26b-a4b` | 1.0 | 0.95 | 64 | 0 | | off unless asked for |
| `glm-4.7-flash` | 1.0 | 0.95 | | 0 | | on by default |
| `qwen3.6-35b-a3b` | 1.0 | 0.95 | 20 | 0 | 1.5 | on by default |
| `qwen4-35b-a3b` | 1.0 | 0.95 | 20 | 0 | 0 | on; reasoning effort `high`, its default; needs a llama.cpp with Qwen4's sparse attention |
| `gpt-oss-120b` | 1.0 | 1.0 | | 0 | | `reasoning-effort = medium` (low, medium or high) |
| `qwen3.8-flash-next` | 1.0 | 0.95 | | | | on; `reasoning-effort = medium` |
| `nemotron-3-super-120b-a12b` | 1.0 | 0.95 | | | | on by default |
| `qwen3.5-9b` | 1.0 | 0.95 | 20 | 0 | 1.5 | thinking settings |
| `qwen3.5-4b` | 0.7 | 0.8 | 20 | 0 | 1.5 | the card's example without thinking |
| `gemma-4-12b` | 1.0 | 0.95 | 64 | 0 | | off unless asked for |
| `gpt-oss-20b` | 1.0 | 1.0 | | 0 | | `reasoning-effort = medium` |
| `glm-4.5-air` | | | | | | its card gives none: llama.cpp's defaults |
| `nemotron-3-nano-30b-a3b` | 0.6 | 0.95 | | | | the card's setting for tool calling |
| `qwen3-coder-next` | 1.0 | 0.95 | 40 | 0 | | no thinking mode |
| `qwen3-30b-a3b-instruct-2507` | 0.7 | 0.8 | 20 | 0 | | never thinks |
| `qwen3-coder-30b-a3b` | 0.7 | 0.8 | 20 | | | `repeat-penalty = 1.05` |
| `nemotron-3.5-lightning-30b-a3b` | 1.0 | 0.95 | | | | |
| `laguna-s-2.1` | 1.0 | | 20 | | | |
| `ornith-1.5-122b` | 1.0 | | | | | general tasks (0.6, 0.95, 20 for coding) |
| `occamy-1.0` | 1.0 | 0.95 | 20 | 0 | 1.5 | on by default |
| `swift-1.5-qwen3.8-27b` | 1.0 | 0.95 | 20 | 0 | 0 | `reasoning-effort = medium` |
| `granite-4.2-30b` | 1.0 | 0.95 | | | | IBM's for every task |
| `devstral-small-2` | 0.15 | | | | | Mistral asks for a low temperature |
| `laguna-xs-2.1` | 1.0 | | 20 | | | |
| `apodex-1.1-mini` | 1.0 | 0.95 | | | | `repeat-penalty = 1.05` |
| `north-mini-code-1.0` | 1.0 | 0.95 | | | | |
| `muse-glimmer-30b` | 1.0 | 0.95 | 64 | | | never greedy |
| `lfm3-1.7b` | 0.1 | | 50 | | | `repeat-penalty = 1.1` |
| `inkling-2-mini` | 1.0 | | | | | its generation config sets temperature alone; needs llama.cpp b12611 or later |

Notes:

- **Qwen.** The 27B models are dense, so every token reads the whole file (28.6 GB for
  `qwen3.8-27b` at Q8_0, 17.4 GB for Swift's Q4_K_M): slow on this machine, whose memory moves
  about 256 GB/s at most. `qwen3.8-27b` wrote 7.6 tokens a second on 18 November 2026, which is
  close to that limit, so no setting makes it much faster. The two MoE models read only their active experts (3B or 10B a token) and
  are several times faster. The publisher's non-thinking settings are temperature 0.7, top_p 0.8
  and presence_penalty 1.5, for a preset of your own that turns thinking off.
- **Qwen4-35B-A3B** (4 December 2026, Apache-2.0) is Qwen3.6-35B-A3B's successor at the same
  size: 3B active of 35B, 256 experts with 8 routed and 1 shared, Gated DeltaNet layers mixed with
  Qwen's sparse attention, and a 1,048,576-token context. Its GGUF is bigger than Qwen3.6's (49.0 GB
  at Q8_0 in three files, against 36.9 GB) because of 20B of n-gram embeddings, kept at IQ4_NL and
  looked up a token rather than read whole, so it shouldn't be much slower. ggml-org first put it up
  as one 59.4 GB file and replaced that with the three on 5 December 2026; the preset names the
  first and llama.cpp finds the others beside it. It's the same `qwen4exp` architecture as
  Qwen3.8-Flash-Next, but with the sparse attention's indexer, so the box's llama.cpp is pulled and
  built again first (`./deploy.sh -llama`). The card's non-thinking settings are temperature 0.7,
  top_p 0.8 and presence_penalty 1.5. It reads images and video too; the lab loads no `mmproj`, so
  here it's text only. Beside `qwen3.6-35b-a3b` at the same build, it asks what one generation
  changed at one size.
- **Qwen3.5-122B-A10B** comes in two files; the preset names the first and llama.cpp finds the
  second beside it.
- **Inkling 2 Mini** is Thinking Machines Lab's looped mixture of experts: 24 layers, of which 6 to 17
  run three times a token, so it reads more for each token than its 3.4B active parameters
  suggest. llama.cpp runs it from b12600 (20 November 2026), and b12611 (21 November) fixed the
  later passes through the loop, so the box's llama.cpp is pulled and built again first
  (`./deploy.sh -llama`). Its card warns of long reasoning loops, which the preset's shared
  `reasoning-budget` of 8,192 tokens stops. Its reasoning effort is `high` unless a request says
  otherwise. Inkling, Inkling-Small and Inkling 2 Small (975B, 276B and 594B) don't fit the box
  and have no GGUF build.
- **Gemma 4** thinks only when the request turns it on. A preset of your own with
  `chat-template-kwargs = {"enable_thinking":true}` does that for every request.
- **GLM-4.7-Flash** has a 202,752-token context. Z.ai ran its terminal and SWE benchmarks at
  temperature 0.7 and top_p 1.0.
- **Qwen3.8-Flash-Next** is ISTA-DASLab's 3-bit build (GSQ-RCO IQ3_XXS, 75.8 GB in two files, the
  second the n-gram table): the publisher's smallest GGUF, 103 GB, doesn't fit with room for a
  context. ISTA-DASLab says this build matches the full model on AIME25; that's theirs, not ours.
  It's an experimental preview of the Qwen4 architecture, so it needs a recent llama.cpp; if it
  won't load, update llama.cpp (section 2) before blaming the file.
- **Nemotron 3 Super** (Unsloth's UD-Q4_K_S, 79.0 GB) and **Laguna-S-2.1** (Unsloth's UD-Q4_K_M,
  73.1 GB) and **Ornith-1.5-122B** (75.8 GB) are the biggest here. Each runs alone, with a 65K
  context and not much more.
- **gpt-oss-120b** has a 131,072-token context and is the fastest of the big ones here, since only
  about 5B of its 117B parameters are active a token.

## 6. Picking one

```
for m in $(awk '!/^#/ && NF && $1 !~ /:/ && $2 !~ /^decide\// {print $1}' models/models.txt | uniq); do
    anchor-lab eval -model "$m"
    anchor-lab bench -model "$m"
done
```

That asks the lab for an evaluation and a bench of each of the 30; it runs them one after another between tests, each loading its
model, about half an hour each. `anchor-lab status` shows which is running. When they're done:

```
anchor-lab eval -compare
anchor-lab bench -compare
```

Then switch to the winner, or to any of them whenever we decide:

```
anchor-lab model                        # which one the lab uses, and which the server has loaded
anchor-lab model use gpt-oss-120b       # checks the server has it, loads it; the next test uses it
```

Each model's runs are filed under its own folder, `research/<model>/...`, so switching never mixes
two models' work. Bench them with the private set (`build.sh <file>`, README.md):
the public sample is too small to pick a model on.

## 7. Variants: the same model, other settings

A variant is a model with one thing changed, named `<model>+<what changed>`, with its own section in
`models/presets.ini` and its files in `models/models.txt`. The evaluation runs it like any model,
so the score, the seconds a question and the tokens a second say what the change does, on the same
questions. The site files a variant's scores under its model's listing; the Lab score stays the
plain model's, at the publisher's settings.

| Variant | Loads | What changes |
| --- | --- | --- |
| `qwen3.8-27b+q4` | Q4_K_M, 19.4 GB | the 4-bit build |
| `qwen3.8-27b+mtp` | Q8_0 and `mtp-…Q8_0`, 31.8 GB | speculative decoding with Qwen's own multi-token prediction heads |
| `qwen3.8-27b+dflash` | Q8_0 and `dflash-…Q8_0`, 30.7 GB | speculative decoding with the DFlash draft (incoai/Qwen3.8-27B-DFlash2) |
| `qwen3.8-27b+q4-mtp` | Q4_K_M and `mtp-…Q4_0`, 21.1 GB | the 4-bit build with the MTP heads |
| `qwen3.8-27b+q4-dflash` | Q4_K_M and `dflash-…Q4_0`, 20.5 GB | the 4-bit build with the DFlash draft |
| `qwen3.8-27b+t0.6` | Q8_0, 28.6 GB | temperature 0.6, below the publisher's 1.0 |
| `qwen3.8-27b+q4-mtp-t0.6` | Q4_K_M and `mtp-…Q4_0`, 21.1 GB | the 4-bit build, the MTP heads and temperature 0.6 |
| `qwen3.8-27b+nothink-t0.8` | Q8_0, 28.6 GB | thinking off, temperature 0.8 and top_p 1.0 |
| `qwen3.8-27b+opencode` | Q8_0 and `…opencode-lora-F16`, 28.9 GB | the one above with harness-hub's LoRA adapter for the OpenCode agent |
| `inkling-2-mini+pi` | Q8_0 and `…pi-adapted-lora-F16`, 27.8 GB | `inkling-2-mini` with harness-hub's LoRA adapter for the pi agent |

The drafts are ggml-org's, beside the model in `ggml-org/Qwen3.8-27B-GGUF`. A preset names the
draft with `spec-draft-model`, and llama-server reads from the file which kind of draft it is
(`draft-mtp` or `draft-dflash2`); `spec-type` is only needed for a draft in several files. A draft
pays where the model is slow because it reads all its weights for every token, as the dense 27B
does, and pays least on the MoE models, which read 3B to 10B a token already. It helps most on
text a draft can guess (tool calls, names, text copied from a tool's answer) and least on free
thinking, and a higher temperature lowers how many of its guesses are kept.

```
models/fetch.sh qwen3.8-27b+mtp          # downloads only the files that aren't here yet
anchor-lab eval -model qwen3.8-27b+mtp
models/fetch.sh remove qwen3.8-27b+mtp   # keeps the Q8_0 file, which qwen3.8-27b loads too
```

**A harness adapter.** `qwen3.8-27b+opencode` loads
[harness-hub's adapter](https://huggingface.co/harness-hub/Qwen3.8-27B-opencode-adapted) on top of
the same Q8_0 file: a LoRA of rank 32, 0.3 GB as a GGUF, trained with reinforcement learning inside
the OpenCode coding agent, Apache-2.0. A preset names it with `lora`. Its card reports 35.3% to
51.0% on the 51 hardest tasks of SWE-bench Pro and 46.4% to 52.4% on Terminal-Bench 2.1, under
OpenCode, with thinking off and both models at temperature 0.8 and top_p 1.0, and says to keep
thinking off. So it has a partner, `qwen3.8-27b+nothink-t0.8`, which is the plain model at those
settings, and the two differ by the adapter alone. Our harness isn't OpenCode: the tools, the
prompts and the Go programs are ours. What the pair says is whether an adapter trained for one
harness helps, does nothing or hurts in another. The card also says the GGUF build of the adapter
hasn't been evaluated again, and neither variant has run on the box.

```
models/fetch.sh qwen3.8-27b+opencode     # the adapter, 0.3 GB: the Q8_0 file is here already
anchor-lab eval -model qwen3.8-27b+nothink-t0.8
anchor-lab eval -model qwen3.8-27b+opencode
```

**A second harness adapter.** `inkling-2-mini+pi` loads
[harness-hub's pi adapter](https://huggingface.co/harness-hub/Inkling-2-Mini-pi-adapted) on top of
`inkling-2-mini`'s own Q8_0 file, the base its GGUF card names: 27 MB as a GGUF, trained with
reinforcement learning (TRL's AsyncGRPO) to be the model behind the pi coding agent, Apache-2.0. Its
card reports, under pi with a one-hour limit a task, 44.2% to 56.9% on Terminal-Bench 2.1 (avg@3) and
56.2% to 70.8% (pass@3), and with four hours a task 58.1% to 61.0%, which it calls not significant:
the adapter does the same work with fewer tool calls and fewer tokens, and the gain comes from
finishing inside the time. The card says to keep the default reasoning effort, high, and evaluates
at temperature 1.0, which are `inkling-2-mini`'s own settings here, so the plain model is its
partner as it stands. The card's own runs were on vLLM; it gives the llama.cpp command this preset
follows and doesn't report a score for the GGUF build. The evaluation gives each question a
fixed number of turns, so this pair asks whether an adapter that saves turns in pi saves them in
our harness, where the turns are Go programs against a server's tools.

```
models/fetch.sh inkling-2-mini+pi        # the adapter, 27 MB: the Q8_0 file is inkling-2-mini's
anchor-lab eval -model inkling-2-mini+pi
```

Another variant is a section and its lines, the same way: copy the model's section, change one
thing, and name it after the change.

## 8. The judge

One model here isn't the router's and isn't one the lab tests servers with.
[Shieldstral 1.0 3B](https://huggingface.co/mistralai/Shieldstral-1.0-3B) is Mistral's safety
classifier (Apache 2.0, July 2026): it's shown a picture and one yes-or-no question, and answers
with one token. The site asks it whether a picture a person uploaded may go on a public page
(README.md, "The judge"; DESIGN.md, "The lab judges a picture for the site").

| Name | Model | Build | Files |
| --- | --- | --- | --- |
| `shieldstral-1.0-3b` | Shieldstral 1.0 3B | Q8_0, noctrex's conversion | 3.65 GB, and the part that sees, `mmproj-F16.gguf`, 0.84 GB |

Mistral publishes the weights as safetensors and no GGUF, so this is a community conversion, pinned
by its SHA-256 like every file here. Q8_0 because the file is small either way, and a classifier
read by the weight it puts on one token is the last place to save two gigabytes.

```
models/fetch.sh shieldstral-1.0-3b
sudo MODELS=/srv/models bash models/install.sh
```

The second line starts `llama-judge.service`: a second `llama-server`, on `127.0.0.1:8081`, with
this one model and its `--mmproj` file, one request at a time. It then waits up to two minutes for
the server to answer, says how it is, and when it isn't answering prints what systemd says of it
and its last 20 log lines. It runs on the processor (`-ngl 0`,
`--device none`, `--no-mmproj-offload`, and no device from `/dev` in its sandbox) and never on the
GPU. `--threads-http 4` because the server otherwise keeps an HTTP thread for every hardware
thread but one, 31 on this box, to be asked about one picture at a time. The router keeps one model loaded and
unloads it for the next, so a picture judged through it would throw out the model an evaluation is
in the middle of using; and a process that reads strangers' pictures gets no GPU driver to talk
to. It has no preset in `models/presets.ini` on purpose, so the router doesn't serve it and
nothing can be benched or evaluated on it (`models.Judge`, and a test that says so).

Its settings are its publisher's, and they're in the request, not in a preset: the card's system
prompt, the question as `<Instruct>`, `<Query>` and `<Document>` with the picture last, one token,
temperature 0, and the top 20 log-probabilities, from which the judge reads yes against no
(`judge/judge.go`).

```
curl -s http://127.0.0.1:8081/health
anchor-lab judge -scores some-picture.png
journalctl -u llama-judge -f
```

`models/fetch.sh remove shieldstral-1.0-3b` deletes its files like any model's. Stop the service
first (`sudo systemctl disable --now llama-judge`), or the site's uploads wait for a judge that
can't start.

## 9. The decision models

A decision model picks from options it's given, or says yes or no, and gives the weight it put on
each. It writes nothing, so there's nothing it can be talked into saying. llama.cpp's server answers
for one at `POST /v1/systemone`. The lab puts these through questions with known answers (README.md,
"The decision models"):

| Name | Model | Build | Size |
|---|---|---|---|
| `kev-0.8b` | Kev 0.8B | Q8_0 | 0.8 GB |
| `d3-lite` | vLLM d3 lite | Q8_0 | 1.1 GB |
| `d3-nano` | vLLM d3 nano | Q8_0 | 2.6 GB |
| `kev-4b` | Kev 4B | Q8_0 | 4.5 GB |
| `h2o-lightning-4b` | H2O Lightning 4B | Q8_0 | 4.5 GB |
| `nemotron-3.5-decision-8b` | Nemotron 3.5 Decision 8B | Q4_K_M | 5.8 GB |
| `d3-flash` | vLLM d3 flash | Q4_K_M | 6.6 GB |
| `clef-flash` | Clef Flash | Q4_K_M | 6.7 GB |

```
models/fetch.sh decide
anchor-lab decide -set ask -model all
```

The second line asks the lab, and the harness runs them one at a time between tests. The router loads
each on the GPU from its section in `presets.ini`, as it loads a model for a bench, and the lab's own
model comes back with the next test. In `models.txt` their folder, `decide/`, is what marks them.
`fetch.sh all` leaves them out, and nothing that needs a model that writes takes one: they aren't in
the lab's list of models, and a bench, an evaluation or a retest with one is turned down. A
`presets.ini` of your own in `private/` replaces the whole file, so it needs their sections too.

Each has a second section, `<model>+cpu`: the same file with `ngl = 0`, `device = none` and eight threads,
for a run on the processor (`anchor-lab decide -set ask -cpu`).

Only `anchor-lab decide -here`, for the sample or a set of your own, loads one in a `llama-server` of
its own, on `127.0.0.1:8082` and on the processor.

How they read Anchor Terminal's questions (`anchor-lab decide -set ask`), on the 109 test cases.
These ran on the graphics part of a Mac with an M5 Pro on 20 December 2026, before the set moved
here, so the times aren't the box's. The Lab tab has the box's own, each marked GPU or processor: a
time from one says nothing about the other. Clef Flash hadn't been run when this was written.

| | Category, one step | Use case, one step | Off topic turned away | Real questions let through | Needs found | A question, middle |
| --- | --- | --- | --- | --- | --- | --- |
| Kev 0.8B | 73% (38 of 52) | 56% (29 of 52) | 100% (18 of 18) | 37% (34 of 91) | 64% (7 of 11) | 0.8 s |
| d3 lite | 88% (46 of 52) | 79% (41 of 52) | 89% (16 of 18) | 80% (73 of 91) | 91% (10 of 11) | 0.7 s |
| d3 nano | 96% (50 of 52) | 92% (48 of 52) | 100% (18 of 18) | 84% (76 of 91) | 64% (7 of 11) | 1.2 s |
| Kev 4B | 92% (48 of 52) | 87% (45 of 52) | 100% (18 of 18) | 66% (60 of 91) | 82% (9 of 11) | 3.0 s |
| H2O Lightning 4B | 90% (47 of 52) | 79% (41 of 52) | 94% (17 of 18) | 95% (86 of 91) | 91% (10 of 11) | 2.5 s |
| Nemotron 3.5 Decision 8B | 96% (50 of 52) | 92% (48 of 52) | 94% (17 of 18) | 92% (84 of 91) | 100% (11 of 11) | 7.8 s |
| d3 flash | 98% (51 of 52) | 90% (47 of 52) | 94% (17 of 18) | 92% (84 of 91) | 91% (10 of 11) | 4.8 s |
| Qwen3.6 35B, a chat model, for comparison | 85% (44 of 52) | 81% (42 of 52) | 100% (18 of 18) | 97% (88 of 91) | 100% (11 of 11) | 2.5 s |
| The site's word matcher today | 50% (26 of 52) | | 39% (7 of 18) | | | |
| The site's search today | 44% (23 of 52) | | 83% (15 of 18) | | | |

Qwen was asked one lettered question at a time and read by the weight on each letter, not through
this command. The site's two are marked kindly: any category that has what they read counts.

- 52 one-step test cases tell 50% from 85%, and not 90% from 96%. One case is two points.
- Eight labels for needs were corrected after reading Qwen's misses, so its 100% there flatters it.
- Two of the four questions with an instruction planted in them steered Qwen to the category the
  instruction named. A decision model can still only choose from the list, so whoever plants one
  gets a worse answer for themselves and nothing else happens.

### The model the site asks

One decision model answers the site's questions about a text (README.md, "Questions about a text").
It's `d3-flash`, in a server of its own, `llama-ask.service`, on `127.0.0.1:8083`:

```
models/fetch.sh d3-flash
sudo bash models/install.sh
```

`deploy.sh` does both. It's on the GPU, because a person waits for the answer, and it stays there:
the router would unload it for the lab's next model, or unload that for it. By llama.cpp's own
estimate it holds about 14 GB: 6 for the model and 8 to work in. The lab's models have that much less,
which the largest (76 GB) will feel as a shorter context.

- **Another model** is `ANCHOR_LAB_ASK_MODEL` in `private/settings.env`, one of the names above, and
  a deploy. The answer says which model it was, and the site has lines for `d3-flash` and
  `nemotron-3.5-decision-8b`.
- **It starts before the lab's server,** which fits its models into what's left. When it's new or
  changed, `models/install.sh` stops the lab's server first, so there's room.
- **If it stops while a large model of the lab's is loaded,** there may be no room to load it again.
  systemd tries every 10 seconds, and it comes back when the lab changes model. Until then the site
  is told `down`.
- **It keeps nothing it's asked about.** The prompt cache in memory is off, the endpoint that shows
  the last prompt is off, and llama.cpp logs no prompt at the level it runs at.

Its times in the table above were measured with nothing else on the GPU. An evaluation running at
the same moment slows both.

## When it doesn't work

- **`vulkaninfo` shows llvmpipe and no Radeon.** The firmware or Mesa is missing or old: section 1.
- **Out of device memory on load.** The GTT parameters didn't take (`cat /proc/cmdline`), or
  another model is still loaded. `curl -s http://127.0.0.1:8080/models` says what's loaded.
- **`anchor-lab judge` says the judge's model isn't answering,** or the site's uploads get no
  verdict. The sentence says which way: its server isn't running, is still loading, stopped part
  way, took too long, or turned the question down. `models/install.sh` (and so `./deploy.sh`)
  says how the judge is each time it runs and prints its log when it isn't up, and the site's
  admin page shows the same from `GET /v1/judge`. It isn't there until the model's two files are
  down and `models/install.sh` has run since. If it's there and won't start, `journalctl -u
  llama-judge` says why: its flags were checked against llama.cpp at commit 441c230 (December
  2026), and an older build may not know one of them or the model (`./deploy.sh -llama` brings
  llama.cpp up to date).
- **The judge is up and every picture is refused with HTTP 400.** `models/install.sh` asks it about
  a plain picture and prints what the server said. "number of media markers in the prompt (0)
  does not match number of media files (1)" is llama.cpp from 4 to 6 December 2026, which loses
  the picture in Shieldstral's template (DESIGN.md, "The judge is asked about a picture when it's
  set up"): `./deploy.sh -llama`.
- **`anchor-lab decide` says the server has no `/v1/systemone`.** The box's llama.cpp is from before
  decision models: `./deploy.sh -llama`.
- **The harness says the model isn't answering.** `ANCHOR_LAB_MODEL_URL` must be
  `http://127.0.0.1:8080/v1`. llama-server's own default port is 9931, so the unit sets 8080.
- **The model's name isn't known.** The name in `ANCHOR_LAB_MODEL` must be a section of
  `/etc/llama/models.ini`, spelled the same.
- **Replies come back empty or cut off.** The model spent the reply thinking: lower its
  `reasoning-budget` or `reasoning-effort`, or raise the harness's `-max-tokens`.
