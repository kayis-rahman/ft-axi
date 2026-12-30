// Package fmcolabgpu is fm-colab-gpu, which runs 3D, video, audio and chat models on an on-demand Colab GPU.
package fmcolabgpu

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/kayis-rahman/ft-axi/internal/axi"
	"github.com/kayis-rahman/ft-axi/internal/colabgpu"
	"github.com/kayis-rahman/ft-axi/internal/invocation"
	"github.com/kayis-rahman/ft-axi/internal/settings"
	"github.com/kayis-rahman/ft-axi/internal/toon"
)

// flagSet joins the flags several commands share.
func flagSet(groups ...[]axi.Flag) []axi.Flag { return slices.Concat(groups...) }

var (
	ownerFlags = []axi.Flag{
		{Name: "owner", Value: "ID", Def: "", Help: "whose runtimes this is, your task key (required, or set FM_COLAB_OWNER)"},
		{Name: "account", Value: "1|2", Def: "", Help: "use only that Colab account"},
	}
	idleFlag  = []axi.Flag{{Name: "idle", Value: "D", Def: colabgpu.DefaultIdle, Help: "stop a warm runtime after this long unused"}}
	gpuFlag   = []axi.Flag{{Name: "gpu", Value: "t4|l4|a100", Def: "", Help: "accelerator (default l4; t4 for music and sfx; mesh, texture and video: not t4)"}}
	keepFlags = []axi.Flag{
		{Name: "reuse", Def: false, Help: "run on your own idle warm runtime, if one is up"},
		{Name: "stop", Def: false, Help: "stop the runtime as soon as this ends"},
		{Name: "timeout", Value: "D", Def: time.Duration(0), Help: "give up and stop after this long (jobs 45m, video 90m; chat: renting and loading, 20m)"},
	}
	jobFlags   = flagSet(gpuFlag, keepFlags, ownerFlags, idleFlag)
	imageFlags = []axi.Flag{
		{Name: "input", Value: "IMAGE", Def: "", Help: "PNG or JPEG of one subject (required)"},
		{Name: "out", Value: "FILE", Def: "", Help: "file to write (required)"},
		{Name: "seed", Value: "N", Def: int64(1), Help: "random seed"},
	}
	meshFlags  = flagSet(imageFlags, []axi.Flag{{Name: "faces", Value: "N", Def: 40000, Help: "simplify to at most N triangles; 0 keeps all"}}, jobFlags)
	videoFlags = flagSet(imageFlags, []axi.Flag{
		{Name: "prompt", Value: "TEXT", Def: "", Help: "what should happen (required)"},
		{Name: "negative", Value: "TEXT", Def: "", Help: "negative prompt, only used with --full"},
		{Name: "size", Value: "WxH", Def: "832x480", Help: "multiples of 16"},
		{Name: "frames", Value: "N", Def: 81, Help: "4n+1; 81 is about 5 s at 16 fps"},
		{Name: "full", Def: false, Help: "20 steps instead of the 4-step LoRA, about 5x slower"},
	}, jobFlags)
	audioFlags = flagSet([]axi.Flag{
		{Name: "prompts", Value: "FILE", Def: "", Help: "tab-separated lines: name, prompt, seconds, seed; # starts a comment (required)"},
		{Name: "out", Value: "DIR", Def: "", Help: "receives NAME.wav per line and provenance.tsv (required)"},
	}, jobFlags)
	spendFlags = []axi.Flag{{Name: "max-units", Value: "N", Def: 5.0, Help: "cap what one server spends; with --api a limit per calendar day"}}
)

var audioHints = map[string]string{"seed": "set each seed as the fourth column of the prompts file"}

// Spec is the tool's command table.
var Spec = axi.Tool{
	Old:         "fm-colab-gpu",
	Description: "Run 3D, video, audio and chat models on an on-demand Colab GPU, and test commands on a Colab machine without one. Jobs, chat and test runs spend compute units.",
	Commands: []*axi.Command{
		{Name: "mesh", Summary: "TRELLIS.2 shape from an image, as GLB", Flags: meshFlags, Examples: []string{"{} mesh --owner KEY --input cat.png --out cat.glb"}},
		{Name: "texture", Summary: "TRELLIS.2 shape with PBR texture; the same image, seed and faces give mesh's shape", Flags: meshFlags},
		{Name: "video", Summary: "Wan 2.2 image to video, as MP4", Flags: videoFlags},
		{Name: "music", Summary: "ACE-Step 1.5 music beds, one WAV per line, 5-300 s", Flags: audioFlags, Hints: audioHints},
		{Name: "sfx", Summary: "Stable Audio Open effects and ambience, 1-47 s", Flags: audioFlags, Hints: audioHints},
		{Name: "chat", Summary: "the settings file's model in the terminal, on a private page or as a local API", Flags: flagSet(
			[]axi.Flag{
				{Name: "web", Value: "PORT", Def: 0, Help: "serve a page only this machine's Tailscale user can open"},
				{Name: "api", Value: "PORT", Def: 0, Help: "serve an OpenAI-compatible API on 127.0.0.1"},
				{Name: "a100", Def: false, Help: "take an A100 (9.59 units an hour) if no L4 is free, without asking"},
				{Name: "until-up", Value: "FILE", Def: "", Help: "with --api, for a scheduler: ask each GPU once; FILE records the outcome"},
			}, spendFlags, jobFlags)},
		{Name: "up", Summary: `start the chat API if it is not running and print its key, "none"`, Flags: flagSet(
			[]axi.Flag{{Name: "api", Value: "PORT", Def: 0, Help: "the API's port (required)"}}, spendFlags, ownerFlags, idleFlag),
			Examples: []string{"{} up --api 8474"}},
		{Name: "test", Args: "<command>...", Summary: "run a listed repository's tests on a shared warm Colab machine without a GPU", Passthrough: true, Min: 1, Max: -1, Flags: flagSet(
			[]axi.Flag{
				{Name: "timeout", Value: "D", Def: 2 * time.Hour, Help: "give up and stop the runtime after this long"},
				{Name: "stop", Def: false, Help: "stop the runtime as soon as the run ends"},
			}, ownerFlags), Examples: []string{"{} test --owner KEY -- go test ./...", "{} test --owner KEY -- 'cd tools && go test ./...'"}},
		{Name: "test warm", Summary: "start a test runtime ahead of the next run", Flags: ownerFlags},
		{Name: "test status", Summary: "test runtimes, this month's units and account 2's floor (read only)", Flags: nil},
		{Name: "test stop", Summary: "stop the idle test runtimes", Flags: []axi.Flag{{Name: "force", Def: false, Help: "also stop one with a run on it"}}},
		{Name: "usage", Summary: "compute units left and burn rate (read only)", Flags: ownerFlags[1:]},
		{Name: "sweep", Summary: "list runtimes and stop this owner's own", Flags: flagSet(
			[]axi.Flag{
				{Name: "force", Def: false, Help: "also stop a runtime with a job on it"},
				{Name: "all", Def: false, Help: "stop every owner's runtimes, for recovery after a crash"},
			}, ownerFlags), Examples: []string{"{} sweep --owner KEY"}},
		{Name: "reap", Hidden: true, Summary: "the detached idle timer", Flags: flagSet(
			[]axi.Flag{{Name: "session", Value: "NAME", Def: "", Help: "the runtime to watch"}}, idleFlag, ownerFlags[1:])},
	},
	Notes: `The runtime starts for the job, stays warm for 5 idle minutes (the API that up starts: 15), then
stops. Any error, interruption or lost connection stops it at once, except a terminal chat question
that loses its connection once the model is loaded: the model stays up for the idle window.
Each job or chat rents its own runtime, as many at once as Colab grants; a refused job asks again
every minute, and Ctrl-C gives up. With a second account signed in, jobs and chat take account 1
and then account 2; usage and sweep cover both.
test runs a command on Colab instead of this Mac, outside its heavy-run line, and never runs it here.
It sends tracked and unignored new files, never keys or .env files, and only from repositories on
the settings list. A *.env file holding no key, such as an engine version and checksum, is sent.
One runtime without a GPU stays warm for 15 idle minutes, shared by every owner.
In the terminal chat, /exit or Ctrl-D leaves the runtime warm; --stop, Ctrl-C or closing the terminal
stops it. When no L4 is free, a person at a terminal is asked before an A100 is taken; a program is
refused unless it passed --a100. --web takes an A100 by itself.
Needs a signed-in colab CLI. sfx needs Stability's licence accepted on Hugging Face. See docs/colab-gpu.md.
`,
}

// Main runs the tool on the words after its name.
func Main(args []string) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	// A caller that closes our output must not kill us before the runtime stops.
	signal.Ignore(syscall.SIGPIPE)
	if code := command(ctx, args, os.Stdin, os.Stdout); code != 0 {
		os.Exit(code)
	}
}

// command returns the exit status.
func command(ctx context.Context, args []string, stdin *os.File, out io.Writer) int {
	call, code, done := Spec.Parse(args, out)
	if done {
		return code
	}
	if err := run(ctx, call, stdin, out); err != nil {
		return axi.Fail(out, err)
	}
	return 0
}

// request is a command line that has been checked, before anything is done.
type request struct {
	name, owner, account string
	idle                 time.Duration
	gpu                  string
}

// check refuses what a command cannot act on, so that a wrong line costs
// nothing.
func check(call *axi.Call) (request, error) {
	r := request{name: call.Command.Name, idle: colabgpu.DefaultIdle}
	has := func(flag string) bool {
		return slices.ContainsFunc(call.Command.Flags, func(f axi.Flag) bool { return f.Name == flag })
	}
	if has("owner") {
		if r.owner = call.String("owner"); r.owner == "" {
			r.owner = os.Getenv("FM_COLAB_OWNER")
		}
	}
	if has("account") {
		if r.account = call.String("account"); !slices.Contains([]string{"", "1", "2"}, r.account) {
			return r, axi.Usagef("--account is 1 or 2, not %q", r.account)
		}
	}
	if has("idle") {
		r.idle = call.Duration("idle")
	}
	missing := func(flag string) error {
		return axi.Usagef("%s needs --%s", r.name, flag).With("Run `" + Spec.Name() + " " + r.name + " --help`")
	}
	need := func(flags ...string) error {
		for _, f := range flags {
			if call.String(f) == "" {
				return missing(f)
			}
		}
		return nil
	}
	switch r.name {
	case "mesh", "texture", "video", "music", "sfx", "chat", "test", "test warm":
		if _, err := colabgpu.OwnerSlug(r.owner); err != nil {
			return r, axi.Usagef("%v", err)
		}
	case "sweep":
		if !call.Bool("all") {
			if _, err := colabgpu.OwnerSlug(r.owner); err != nil {
				return r, axi.Usagef("%v", err)
			}
		}
	}
	var err error
	switch r.name {
	case "up":
		if call.Int("api") <= 0 {
			err = missing("api")
		}
	case "mesh", "texture", "video":
		if err = need("input", "out"); err != nil {
			return r, err
		}
		ext := ".glb"
		if r.name == "video" {
			ext = ".mp4"
			if _, e := video(call); e != nil {
				return r, e
			}
		}
		if !strings.EqualFold(filepath.Ext(call.String("out")), ext) {
			return r, axi.Usagef("--out for %s must end in %s", r.name, ext)
		}
		r.gpu, err = pickGPU(call.String("gpu"), "L4", "L4", "A100")
	case "music", "sfx":
		if err = need("prompts", "out"); err != nil {
			return r, err
		}
		r.gpu, err = pickGPU(call.String("gpu"), "T4", "T4", "L4", "A100")
	case "chat":
		err = checkChat(call)
		if err == nil {
			r.gpu, err = pickGPU(call.String("gpu"), "", "T4", "L4", "A100")
		}
	}
	return r, err
}

func checkChat(call *axi.Call) error {
	others := func(allowed ...string) bool {
		return slices.ContainsFunc(call.Command.Flags, func(f axi.Flag) bool {
			return call.Given(f.Name) && !slices.Contains(allowed, f.Name)
		})
	}
	switch {
	case call.Int("api") != 0:
		if others("api", "owner", "max-units", "until-up", "idle") {
			return axi.Usagef("--api takes only --owner, --max-units, --until-up and --idle")
		}
	case call.String("until-up") != "":
		return axi.Usagef("--until-up needs --api")
	case call.Int("web") != 0:
		if others("web", "owner", "account", "max-units", "idle") {
			return axi.Usagef("--web takes only --owner, --account, --max-units and --idle")
		}
	}
	return nil
}

func video(call *axi.Call) (colabgpu.Video, error) {
	v := colabgpu.Video{Prompt: call.String("prompt"), Negative: call.String("negative"), Frames: call.Int("frames"), Full: call.Bool("full"), Seed: call.Int64("seed")}
	size := call.String("size")
	if n, err := fmt.Sscanf(size, "%dx%d", &v.Width, &v.Height); err != nil || n != 2 || v.Width < 16 || v.Height < 16 || v.Width%16 != 0 || v.Height%16 != 0 {
		return v, axi.Usagef("--size %q must be WxH in multiples of 16", size)
	}
	if v.Frames < 5 || v.Frames%4 != 1 {
		return v, axi.Usagef("--frames must be 4n+1, at least 5")
	}
	if v.Prompt == "" {
		return v, axi.Usagef("video needs --prompt")
	}
	return v, nil
}

func run(ctx context.Context, call *axi.Call, stdin *os.File, out io.Writer) error {
	r, err := check(call)
	if err != nil {
		return err
	}
	tool, err := NewTool(r.idle)
	if err != nil {
		return err
	}
	tool.Owner, tool.Account, tool.Stdout = r.owner, r.account, out
	// Read before anything is rented; jobs need no settings file.
	if r.name == "chat" || r.name == "up" {
		if tool.Model, err = settings.LoadChat(); err != nil {
			return err
		}
	}
	switch r.name {
	case "test", "test warm", "test status", "test stop":
		return runTest(ctx, tool, r.name, call)
	case "up":
		hold := upIdle
		if call.Given("idle") {
			hold = r.idle
		}
		return bringUp(ctx, tool, call.Int("api"), call.Float("max-units"), hold)
	case "usage":
		return tool.Usage(ctx)
	case "sweep":
		return tool.Sweep(ctx, call.Bool("force"), call.Bool("all"))
	case "reap":
		return tool.Reap(call.String("session"))
	case "chat":
		if api := call.Int("api"); api != 0 {
			return serveAPI(ctx, tool, api, call.Float("max-units"), call.String("until-up"))
		}
		if web := call.Int("web"); web != 0 {
			return serveChat(ctx, tool, web, call.Float("max-units"))
		}
		return tool.Chat(ctx, colabgpu.Chat{GPU: r.gpu, Reuse: call.Bool("reuse"), Stop: call.Bool("stop"), Startup: call.Duration("timeout"),
			In: stdin, TakeA100: call.Bool("a100"), NoPrompt: !terminal(stdin)})
	case "music", "sfx":
		return runAudio(ctx, tool, r, call, out)
	}
	return runImage(ctx, tool, r, call, out)
}

// terminal reports whether a person is typing into f. The null device is a
// character device too, so the file's mode cannot tell.
func terminal(f *os.File) bool {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), getTermios, uintptr(unsafe.Pointer(&t)))
	return errno == 0
}

// runImage renders a mesh or a video from one image.
func runImage(ctx context.Context, tool *colabgpu.Tool, r request, call *axi.Call, out io.Writer) error {
	work, err := os.MkdirTemp("", "fm-colab-gpu-in-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	outPath, err := filepath.Abs(call.String("out"))
	if err != nil {
		return err
	}
	job := colabgpu.Job{Notebook: "trellis", GPU: r.gpu, Reuse: call.Bool("reuse"), Stop: call.Bool("stop")}
	limit, ext := 45*time.Minute, ".glb"

	// The image is re-encoded to PNG so the runtime always gets what it expects.
	src := filepath.Join(work, "in.png")
	job.Inputs = append(job.Inputs, colabgpu.File{Local: src, Remote: "/content/in.png"})
	if err := toPNG(call.String("input"), src); err != nil {
		return err
	}
	var workflow []byte
	if r.name == "video" {
		job.Notebook, limit, ext = "video", 90*time.Minute, ".mp4"
		v, err := video(call)
		if err != nil {
			return err
		}
		workflow, err = v.Workflow()
		if err != nil {
			return err
		}
	} else if workflow, err = colabgpu.ModelWorkflow(call.Int64("seed"), call.Int("faces"), r.name == "texture"); err != nil {
		return err
	}
	dst := filepath.Join(work, "workflow.json")
	job.Inputs = append(job.Inputs, colabgpu.File{Local: dst, Remote: "/content/workflow.json"})
	if err := os.WriteFile(dst, workflow, 0o600); err != nil {
		return err
	}
	job.Output = colabgpu.File{Local: outPath, Remote: "/content/out" + ext}
	if t := call.Duration("timeout"); t > 0 {
		limit = t
	}
	job.Timeout = limit
	if err := tool.Run(ctx, job); err != nil {
		return err
	}
	return wrote(out, outPath)
}

func wrote(out io.Writer, path string) error {
	var d toon.Doc
	d.Field("wrote", path)
	_, err := io.WriteString(out, d.String())
	return err
}

// NewTool is the Colab tool as this computer's account sign-ins and state set it up.
func NewTool(idle time.Duration) (*colabgpu.Tool, error) {
	self, selfArgs, err := invocation.Command()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	state := os.Getenv("FM_COLAB_GPU_STATE")
	if state == "" {
		state = filepath.Join(home, ".cache", "fm-colab-gpu")
	}
	bin := os.Getenv("FM_COLAB_BIN")
	if bin == "" {
		bin = "colab"
	}
	// Test seam: shorten the idle window. The reaper gets it back via --idle.
	if v := os.Getenv("FM_COLAB_GPU_IDLE"); v != "" && idle == colabgpu.DefaultIdle {
		if idle, err = time.ParseDuration(v); err != nil {
			return nil, fmt.Errorf("FM_COLAB_GPU_IDLE: %w", err)
		}
	}
	// The folder is account 2's CLOUDSDK_CONFIG, where gcloud writes this file.
	signIn2 := filepath.Join(home, ".config", "fm-colab-gpu", "account2", "application_default_credentials.json")
	return &colabgpu.Tool{Colab: bin, StateDir: state, Ledger: filepath.Join(state, "test-ledger.json"), Self: self, SelfArgs: selfArgs, Idle: idle, Log: os.Stderr, SignIn2: signIn2}, nil
}

// pickGPU returns the asked accelerator, or def when none is asked, if it is one
// of allowed. Every 3D and video job fits an L4 and audio fits a T4; an A100 is
// used only when asked.
func pickGPU(asked, def string, allowed ...string) (string, error) {
	if asked == "" {
		return def, nil
	}
	for _, a := range allowed {
		if strings.EqualFold(asked, a) {
			return a, nil
		}
	}
	return "", axi.Usagef("--gpu %s is not allowed (use %s)", asked, strings.ToLower(strings.Join(allowed, " or ")))
}

// runAudio renders a prompts file on one runtime into a folder of WAV files.
func runAudio(ctx context.Context, tool *colabgpu.Tool, r request, call *axi.Call, stdout io.Writer) error {
	command, prompts, out := r.name, call.String("prompts"), call.String("out")
	// sfx: Stable Audio Open makes at most about 47 s per clip.
	minSec, maxSec := 5.0, 300.0
	if command == "sfx" {
		minSec, maxSec = 1.0, 47.0
	}
	f, err := os.Open(prompts)
	if err != nil {
		return err
	}
	clips, err := colabgpu.ParseClips(f, minSec, maxSec)
	f.Close()
	if err != nil {
		return err
	}
	outDir, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	job := colabgpu.Job{Notebook: command, GPU: r.gpu, Reuse: call.Bool("reuse"), Stop: call.Bool("stop")}
	work, err := os.MkdirTemp("", "fm-colab-gpu-in-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	data, err := colabgpu.ClipsJSON(clips)
	if err != nil {
		return err
	}
	jobFile := filepath.Join(work, "job.json")
	if err := os.WriteFile(jobFile, data, 0o600); err != nil {
		return err
	}
	zipFile := filepath.Join(work, "out.zip")
	job.Inputs = []colabgpu.File{{Local: jobFile, Remote: "/content/job.json"}}
	if command == "sfx" {
		// The weights are gated: check access first so a refusal costs no runtime,
		// then hand the runtime the person's sign-in for its one download.
		token, err := colabgpu.HFToken()
		if err != nil {
			return err
		}
		if err := colabgpu.CheckStableAudioAccess(ctx, token, colabgpu.StableAudioProbe); err != nil {
			return err
		}
		tokenFile := filepath.Join(work, "hf_token")
		if err := os.WriteFile(tokenFile, []byte(token), 0o600); err != nil {
			return err
		}
		job.Inputs = append(job.Inputs, colabgpu.File{Local: tokenFile, Remote: "/content/hf_token"})
	}
	job.Output = colabgpu.File{Local: zipFile, Remote: "/content/out.zip"}
	limit := 45 * time.Minute
	if t := call.Duration("timeout"); t > 0 {
		limit = t
	}
	job.Timeout = limit
	if err := tool.Run(ctx, job); err != nil {
		return err
	}
	if err := colabgpu.UnpackClips(zipFile, outDir, clips); err != nil {
		return err
	}
	return wrote(stdout, outDir)
}

func toPNG(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	img, format, err := image.Decode(f)
	// Other tools in this program register more formats than these two.
	if err == nil && format != "png" && format != "jpeg" {
		err = image.ErrFormat
	}
	if err != nil {
		return fmt.Errorf("%s is not a PNG or JPEG image: %w", src, err)
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(out, img), out.Close())
}
