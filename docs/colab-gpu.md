# Colab GPU jobs

`fm-colab-gpu` runs 3D, video, audio and chat models on an on-demand Google Colab GPU, from any project.
Run `fm-colab-gpu --help` for commands and options.
Every job and `sweep` needs an owner, normally your task key: `--owner TASK-1` or `FM_COLAB_OWNER=TASK-1`.

## Setup

Sign in the official `colab` CLI once so that `colab usage` works.
Build the helper with `go build -o bin/ ./cmd/... && bin/ft-axi link`.

```sh
export FM_COLAB_OWNER=TASK-1   # or pass --owner on each command
fm-colab-gpu mesh    --input subject.png --out mesh.glb
fm-colab-gpu texture --input subject.png --out textured.glb
fm-colab-gpu video   --input frame.png --prompt "..." --out clip.mp4
fm-colab-gpu music   --prompts beds.tsv --out beds/
fm-colab-gpu sfx     --prompts fx.tsv --out fx/
fm-colab-gpu chat
fm-colab-gpu sweep
fm-colab-gpu usage
```

## Jobs side by side

Every job and chat rents its own runtime, so they run at the same time, as many as Colab grants the account.
Colab does not publish that number, and it can change.
Jobs running together spend units together: each runtime is billed for itself.

When Colab grants no runtime, because it has no free machine or the account holds all it may, a job waits and asks again every minute until it gets one.
For each refusal it says which it was: `no free machine` (HTTP 503), or `this account already holds a GPU` (Colab's `precondition failed`, 412).
Colab words the second one as possibly a temporary usage limit too.
A refused ask costs nothing, and Ctrl-C gives up.
`--timeout` starts counting once the runtime is granted, so the wait does not use it up.
The terminal chat does not wait: it asks a person about an A100, takes one with `--a100`, or ends.

Each running job holds a lock on its own runtime, which keeps the idle timer and `sweep` off it.
A program of your own that rents from Colab needs no lock; give its runtimes names that do not start with `fmgpu-`, so `sweep` leaves them alone.

## A second account

Jobs and chat ask account 1 first and take account 2 when Colab refuses them there; `--account 1|2` picks one.
`usage` and `sweep` cover both.
Without the second sign-in everything runs on account 1 as before.
Colab's terms bar using several accounts to get around its limits, and Google may restrict accounts that do.

Account 2 signs in through [gcloud](https://cloud.google.com/sdk), into its own folder, so it replaces neither account 1's sign-in nor your gcloud one.
Once, choosing the second account in the browser:

```sh
CLOUDSDK_CONFIG=~/.config/fm-colab-gpu/account2 gcloud auth application-default login \
  --scopes=openid,https://www.googleapis.com/auth/cloud-platform,https://www.googleapis.com/auth/userinfo.email,https://www.googleapis.com/auth/colaboratory
```

The file it writes, `application_default_credentials.json` in that folder, gives wide access to the account in Google Cloud.
The tool keeps it mode 600, never reads its contents or prints them, and passes only its path to the `colab` CLI.
Delete the file to go back to one account.
Accept the Colab terms once in a browser signed in as that account before its first job.

## Runtime lifecycle

A job starts its own runtime and, on success, leaves it warm for 5 idle minutes unless `--stop` is given.
Pass `--reuse` to run the next job on your own idle warm runtime; if none is idle, it rents another.
Without `--reuse` a job rents its own, even while a warm one is up.
Any error or interruption stops the runtime at once.
So does a lost connection: when the colab CLI prints "RuntimeError: Connection was lost." the job ends with an error and releases the runtime, instead of waiting for its time limit.
There is no automatic retry; run the job again.
The terminal chat handles a [lost connection during an answer](#a-lost-connection-during-a-terminal-answer) differently.
The idle timer is a detached process on this machine, so a job that is killed is still cleaned up.
It cannot act while this machine is asleep or off, so run `sweep` after a crash or a long sleep.
Runtimes are named after their owner, such as `fmgpu-task-1-l4-<time>`.
A job reuses, stops and replaces only its own owner's runtimes, and `sweep` stops only its owner's.
Another owner's runtime is left alone and the job starts its own beside it.
`sweep` leaves a runtime with a job running on it and says so; `--force` stops it anyway.
`sweep --all` stops every runtime whose name starts with `fmgpu-`, owner or not, for recovery after a crash.
Runtimes started before owners existed have no owner and are stopped only by `sweep --all`.

## Test runs on a machine without a GPU

`ft-axi colab test` runs a repository's test command on Colab instead of this Mac, so it takes no turn in the Mac's heavy-run line. Never put it inside `infinitary-load-axi run`; it refuses to run there.

```sh
ft-axi colab test --owner TASK-1 -- go test ./...
ft-axi colab test --owner TASK-1 -- 'cd tools && go test ./...'   # one quoted word is a shell line
ft-axi colab test warm --owner TASK-1   # start a runtime ahead of the next run
ft-axi colab test status                # runtimes, this month's units, account 2's floor
ft-axi colab test stop                  # stop the idle ones; --force stops a busy one
```

The command runs in the folder you call it from, on a fresh copy of the working copy.
Sent are the tracked files as they are on disk and the new files git does not ignore.
Never sent are keys, keystores, `.env` and `.env.*` files, service account files and any file holding a private key; a `*.env` file is sent only when it holds no key or credential, such as one holding just an engine version and checksum. The result lists the files left out under `not_sent`.
The copy goes up as one compressed archive in parts of 20 MB, each tried three times, and the runtime joins them; a large checkout on a link slower than about 7 Mbit/s up can still fail.
The copy has one commit and no history, so a test that reads git history fails there.
A pass on Linux replaces no check a project requires on a Mac or on its pull requests.

The command never runs the tests on this Mac. When it refuses or fails, declare the run in the heavy-run line yourself.
Output is printed, and added to the run's log, while setup and the command run. The command reads an empty input, so one that waits for typing gets end of file.
The result names the exit status and a log file of the whole output; the newest 20 logs are kept.

Every `colab test` call, refused and failed ones too, and every `test run` that comes to ask Colab, also adds one line of JSON to `test-runs.jsonl` beside the units ledger (`~/.cache/fm-colab-gpu` unless `FM_COLAB_GPU_STATE` says otherwise), which is never trimmed.
It holds `time`, `repo`, `owner`, `account`, `line_wait_seconds` (the wait in the heavy-run line before `test run` asked, else 0), `queue_seconds` (asking for and waiting on a runtime), `run_seconds` (sending, setup and tests), `exit` (the command's status, `null` when none was reported), `reused`, and `refused` or `failed` with a reason from a fixed list.
It holds no command, output or file text.
A wrong command line, `warm`, `status`, `stop` and a killed process add no line.

One runtime stays warm for 15 idle minutes and every owner shares it, with its downloaded tools; a second is rented only while the first is busy.
A failing test leaves the runtime warm. A lost connection, a run past `--timeout` (2 hours), Ctrl-C or a run that reports no exit status stops it.
When Colab grants none, the run asks again every minute.

Spend is bounded twice. Every rented hour is counted on this Mac at 0.08 units, and a run is refused once the month reaches `monthly_units`.
The second account is left alone when the run could take its balance below `account2_floor`.
The count misses runtimes another computer rents.
The idle stop cannot act while this Mac sleeps.

Which repositories may be sent, what each needs on the runtime and which account is asked first come from `colab_test` in the [settings file](settings.md). Without it nothing is sent.
Sending code to Colab gives it to Google under its terms. Which runs to send there instead of running on this Mac is the owner's rule.

## Queue first, then Colab

`ft-axi test run` waits in the heavy-run line and runs the command on this Mac if the line starts it within 30 minutes.
Otherwise it runs the command on Colab, as `colab test` does.
Run it directly, with the run's needs as flags; it declares them to the line itself.

```sh
ft-axi test run --owner TASK-1 --processors 2 --memory-mib 1100 -- go test ./...
```

`--switch-after` changes the wait. The line says nothing about how long a wait will be, so the wait so far decides.

The command runs once, in one of the two places; `ran` in the result says which.
The run keeps its place in the line until Colab has a runtime for it.
It stays in the line, and says why, when Colab cannot take it: no `colab_test` settings, an unlisted repository, the month's cap or account 2's floor.
If the line starts it while Colab is still being asked, it runs on this Mac.
Once it is sent to Colab it is taken out of the line, and a Colab run that ends without a result is not run here: declare it again yourself.

Use it only for a command Linux can run without git history or `.env` files.
It needs `infinitary-load-axi` on the search path.

## Saved setup

Each model's install steps and run steps are the notebooks in `internal/colabgpu/notebooks/`.
Model weights are downloaded onto each new runtime and reused only while it is warm.
Google Drive is not used as a cache because mounting it needs a browser consent on every new runtime.

## 3D jobs

`mesh` and `texture` run Microsoft TRELLIS.2 through ComfyUI's built-in nodes, on an L4 unless `--gpu a100` is given.
`texture` does not paint an existing mesh file.
It rebuilds the shape from the image, and the same image, `--seed` and `--faces` give the same shape as `mesh`.
Microsoft's own code is not used because it needs NVIDIA's `nvdiffrast`, whose licence allows non-commercial use only.

## Audio jobs

`music` (ACE-Step 1.5) and `sfx` (Stable Audio Open 1.0) take a prompts file and write one WAV per line into `--out`, on one runtime, a T4 unless `--gpu l4|a100` is given.
Each line is tab-separated: `name`, `prompt`, `seconds`, `seed`; blank lines and lines starting with `#` are skipped.
`music` allows 5 to 300 seconds a clip and renders instrumentals only; `sfx` allows 1 to 47 seconds.
The same prompt, seconds and seed give the same clip on the same model revision.

`--out` also gets `provenance.tsv`: per file the model, its exact version, licence, prompt, seed, seconds and date, for AI disclosure labels.
A re-run replaces the rows of the files it makes and keeps the others.

`sfx` weights are gated on Hugging Face.
Accept the Stability AI Community License once, signed in as the account that will download, at <https://huggingface.co/stabilityai/stable-audio-open-1.0>, then run `hf auth login` (or set `HF_TOKEN`).
The licence is free under 1 million US dollars of annual revenue; accepting it is the account holder's confirmation that this holds.
The tool checks access before renting a runtime, uploads the token only to that runtime for the one download, deletes it there at once, and never prints it; use a read-only token.
Audio is one-shot like the other jobs, never a standing service.

## Chat

`chat` serves the model the [settings file](settings.md) names with llama.cpp, the build picked by the GPU's memory, and answers one question a line, keeping the conversation.
It is for your own use only: the model server listens on the runtime's own localhost, questions travel through the colab CLI, and no link or proxy is opened, as Colab's terms require.

It starts an L4 (2.73 compute units an hour). When Colab refuses an L4, saying whether it has no free machine or the account already holds a GPU, it asks before taking an A100 (9.59 units an hour); `--gpu a100` takes one directly. A program, whose input is not a terminal, is never asked: it is refused unless it passed `--a100`, which takes the A100 without asking.
The chat rents nothing while it asks.
Each build in the settings names the GPU memory it needs, its window in tokens and its files. `--gpu t4` is the only way to a T4.

A T4 chat asks for the high-memory machine, 2.17 units an hour, which needs a Colab plan that allows it: on the standard one a model can load and then never answer.

A new runtime takes a few minutes to download and load the model (a 35B model took about 4.5), and each one downloads it again.
The chat fails, and the runtime stops, if the model is not on the GPU.
`--timeout` limits renting and loading (default 20 minutes each); an answer has no time limit, but one that goes silent for 3 minutes is treated as hung.

| How the chat ends | Runtime |
| --- | --- |
| 5 minutes with no question after the last answer, or after one that lost its connection | stops, and the command exits |
| `/exit` or Ctrl-D | stays warm until 5 minutes after the last answer; `chat --reuse` returns to it with a new conversation |
| `/exit` or Ctrl-D with `--stop` | stops at once |
| Ctrl-C, closed terminal or any other error | stops at once |
| the process is killed | the idle timer stops it within about 5 minutes |

When the conversation outgrows the model's window, the oldest exchanges are forgotten.
The colab CLI keeps its own local log of each run's output, which includes the answers in encoded form.

### A lost connection during a terminal answer

Loading the model again costs minutes of paid time, so in the terminal a connection that fails during a question does not stop the runtime.
The page from `--web` still stops it.
A question whose upload Colab refuses is sent three times.
A link to the runtime that drops before any of the answer arrived is asked again, three times in all.
A question that still gets no answer says so and is left out of the conversation; ask it again.
An answer cut off part way stays as far as it got and says it may be incomplete.
The 5 minute idle window then starts again.
An error that the runtime or the model server reports still stops the runtime.

### API for this computer

`fm-colab-gpu chat --api 8474 --owner <key>` serves an OpenAI-compatible API at `http://127.0.0.1:8474/v1`, the model listed under the settings' `chat.model`, for programs on this computer such as a coding agent.
It needs no key and no Tailscale: it listens on localhost only, so do not use it on a shared machine.
It passes `tools`, streaming and the whole conversation to the model, with thinking off unless the caller sets `chat_template_kwargs`.
The model holds as many tokens as the build's window, prompt and answer together; a longer request is refused with `exceed_context_size_error`.
The runtime starts with the command, stops after 5 minutes without a request (`--idle D` changes it) and starts again on the next one.
While it loads, or while Colab is full, a request gets a 503 to retry.
The retries every minute work as on the page below. `--max-units` is here a limit per calendar day: the count is kept in the state folder, so restarting the server does not reset it. A server killed while a GPU is up does not record that runtime.
A request whose upload Colab refuses is sent three times. A link to the runtime that drops before any of the answer arrived is asked again, three times in all. A request that still fails gets a 502 and the model stays loaded until the idle stop.
A restarted server takes over the runtime a killed one left loaded.

#### Started by the first request

`fm-colab-gpu up --api 8474` leaves that API running in the background and prints the placeholder key `none`. When the port already answers it only prints the key.
The server it starts holds the GPU for 15 idle minutes (`--idle D` changes it), runs as the settings' `chat.api_owner` (`chat-api` without one) and writes `api-8474.log` and `api-8474.pid` in the state folder.
Pi runs a key command before every request, so with this in the provider in `~/.pi/agent/models.json` the first message starts the server, also after the computer restarts, with nothing scheduled or started at login:

```json
"apiKey": "!$HOME/.local/bin/fm-colab-gpu up --api 8474"
```

Keep the binary somewhere lasting for this: `ft-axi install` puts it in `~/.local/bin` ([Signed install](install.md)).
Anything else that wants the model running runs the same command, or sends the API a request. Starting it rents a GPU, so do that only when the person asked.
To stop the server, `kill "$(cat ~/.cache/fm-colab-gpu/api-8474.pid)"`, then `fm-colab-gpu sweep --owner chat-api`.

To leave the waiting to the computer's scheduler, such as launchd, run it every minute with `--until-up <file>`.
Each run asks L4 and then A100 once and ends if neither is free; no second run starts while one is going.
Once the model is up the run keeps serving, and the file says `ready`; a failure that retrying cannot fix writes `failed` and the reason, as does a third lost connection to a runtime.
While the file exists, later runs ask Colab for nothing; delete it to try again.
In launchd set `AbandonProcessGroup`, so the idle timer outlives the job.

### On a phone

`fm-colab-gpu chat --web 8473 --owner <key>` puts the chat on a page at `https://<this machine's tailnet name>:8473/`.
It needs Tailscale signed in on this machine with HTTPS certificates enabled, and runs `tailscale serve` in the foreground, so the address goes away with the command.
There is no public address: the server listens on localhost, only tailnet devices reach `tailscale serve`, and the page answers only requests from the Tailscale user that owns this machine.
Anything running on this machine can reach the localhost port directly, so do not use `--web` on a shared machine.
The page relays each question through the colab CLI as the terminal chat does; nothing on the runtime is exposed.
Colab's FAQ bars using a web page as the main way in only for runtimes without a paid compute-unit balance, so keep a positive balance.

The runtime starts once the page is up, stops after 5 minutes without a question (or with the Stop button), and the page's Start button rents a new one with a new conversation.
When Colab refuses an L4 it takes an A100 without asking. While Colab refuses both, the page says whether there is no free machine or the account already holds a GPU, and tries again every minute until it has one or you press Stop; a refused attempt costs nothing.
`--max-units` (default 5) caps what one server spends across all its runtimes, counted from rental time at the hourly rates above; restarting the command starts the count again.
The command keeps running between runtimes; end it with Ctrl-C, which also stops a running one.

## Models and licences

| Job | Source | Licence |
| --- | --- | --- |
| all | ComfyUI v0.47.5 | GPL-3.0 |
| mesh, texture | `Comfy-Org/TRELLIS.2` revision `430a9d09`, repackaged from `microsoft/TRELLIS.2-4B` | MIT |
| mesh, texture | DINOv3 ViT-L image encoder, bundled in `Comfy-Org/TRELLIS.2` | [DINOv3 License](https://ai.meta.com/resources/models-and-libraries/dinov3-license/) |
| mesh, texture | `Comfy-Org/BiRefNet` revision `884af709` | MIT |
| video | `Comfy-Org/Wan_2.2_ComfyUI_Repackaged`, I2V 14B FP8 | Apache-2.0 |
| video | lightx2v 4-step LoRAs from the same repository | Apache-2.0 |
| music | `ACE-Step/ACE-Step-1.5` v0.1.8 code, `ACE-Music/Ace-Step1.5` revision `19671f40` turbo weights | MIT |
| chat | llama.cpp release b13642 | MIT |
| chat | the model you name in the settings file | its own |
| sfx | `stabilityai/stable-audio-open-1.0` revision `f21265c1`, diffusers `StableAudioPipeline` | [Stability AI Community License](https://huggingface.co/stabilityai/stable-audio-open-1.0/blob/main/LICENSE.md) |

The DINOv3 License allows commercial use, forbids military and other trade-controlled uses, and binds anyone who uses the weights.
