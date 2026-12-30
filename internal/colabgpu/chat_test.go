package colabgpu

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kayis-rahman/ft-axi/internal/settings/settingstest"
)

// standIns runs the test binary as the other programs the chat tests need: the
// detached reaper, a chat process to kill, and the tools the setup cell calls
// on the runtime.
func standIns() {
	if len(os.Args) > 5 && os.Args[1] == "reap" && os.Getenv("FAKE_REAP_STATE") != "" {
		idle, _ := time.ParseDuration(os.Args[5])
		tool := &Tool{Colab: os.Args[0], StateDir: os.Getenv("FAKE_REAP_STATE"), Idle: idle, Log: io.Discard}
		_ = tool.Reap(os.Args[3])
		os.Exit(0)
	}
	if state := os.Getenv("FAKE_CHAT_CHILD"); state != "" && len(os.Args) == 1 {
		os.Unsetenv("FAKE_CHAT_CHILD")
		os.Setenv("FAKE_REAP_STATE", state)
		tool := &Tool{Colab: os.Args[0], StateDir: state, Self: os.Args[0], Owner: "demo-29", Model: settingstest.Example().Chat, Idle: 2 * time.Second, Log: os.Stderr}
		_ = tool.Chat(context.Background(), Chat{In: os.Stdin})
		os.Exit(0)
	}
	root := os.Getenv("FMQ_ROOT")
	if root == "" {
		return
	}
	switch filepath.Base(os.Args[0]) {
	case "curl":
		fakeCurl(root, os.Args[1:])
	case "nvidia-smi":
		if slices.Contains(os.Args, "--query-gpu=memory.total") {
			fmt.Println(cmp.Or(os.Getenv("FAKE_GPU_TOTAL"), "23034"))
			break
		}
		fmt.Println(os.Getenv("FAKE_GPU_MIB"))
	case "llama-server":
		fakeLlama(root, os.Args[1:])
	default:
		return
	}
	os.Exit(0)
}

func fakeCurl(root string, args []string) {
	url := args[len(args)-1]
	if strings.HasSuffix(url, "/health") {
		if _, err := os.Stat(filepath.Join(root, "serving")); err != nil {
			os.Exit(7)
		}
		return
	}
	appendLine(filepath.Join(root, "downloads"), url)
	if i := slices.Index(args, "-o"); i >= 0 {
		_ = os.WriteFile(args[i+1], []byte("gguf"), 0o600)
		return
	}
	// A release archive on stdout; llama's holds a server that is this binary.
	gz := gzip.NewWriter(os.Stdout)
	tw := tar.NewWriter(gz)
	if strings.Contains(url, "/llama-b13642-bin") {
		self, _ := os.Readlink(filepath.Join(root, "bin", "curl"))
		_ = tw.WriteHeader(&tar.Header{Name: "llama-b13642/llama-server", Typeflag: tar.TypeSymlink, Linkname: self})
	}
	_ = tw.Close()
	_ = gz.Close()
}

// fakeLlama sees the GPU only while the driver's library path is still there, as
// on a real runtime.
func fakeLlama(root string, args []string) {
	if slices.Contains(args, "--list-devices") {
		fmt.Println("Available devices:")
		if os.Getenv("FAKE_NO_GPU") != "" {
			fmt.Println("ggml_cuda_init: failed to initialize CUDA: no CUDA-capable device is detected")
		}
		if strings.Contains(os.Getenv("LD_LIBRARY_PATH"), "/usr/lib64-nvidia") && os.Getenv("FAKE_NO_GPU") == "" {
			fmt.Println("  CUDA0: NVIDIA L4 (22563 MiB, 22000 MiB free)")
		}
		return
	}
	appendLine(filepath.Join(root, "served"), strings.Join(args, " "))
	_ = os.WriteFile(filepath.Join(root, "serving"), nil, 0o600)
}

func appendLine(path, line string) {
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	_, _ = fmt.Fprintln(f, line)
	_ = f.Close()
}

// fakeUpload keeps what was sent to the runtime under FAKE_COLAB_DIR.
func fakeUpload(local, remote string) {
	dir := os.Getenv("FAKE_COLAB_DIR")
	if dir == "" {
		return
	}
	raw, _ := os.ReadFile(local)
	_ = os.WriteFile(filepath.Join(dir, filepath.Base(remote)), raw, 0o600)
	if filepath.Base(remote) == "ask.json" {
		appendLine(filepath.Join(dir, "asks"), string(raw))
	}
}

func fakeLoad() {
	fmt.Println("[colab] Executing cell 1/1 - serve...")
	holdUntil("FAKE_COLAB_LOADED")
	if os.Getenv("FAKE_COLAB_CHAT") == "cpu" {
		fmt.Println("FMQ-NOT-ON-GPU: only 4 MiB of graphics memory in use")
		os.Exit(1)
	}
	fmt.Println("FMQ-READY: 18806 MiB of graphics memory in use")
}

// fakeAnswer streams a reply in llama-server's format through the uploaded jq
// program, as the ask cell does, between the lines the colab CLI prints.
func fakeAnswer() {
	dir := os.Getenv("FAKE_COLAB_DIR")
	var ask struct{ Messages []message }
	raw, _ := os.ReadFile(filepath.Join(dir, "ask.json"))
	_ = json.Unmarshal(raw, &ask)
	question := ask.Messages[len(ask.Messages)-1].Content
	chunk := func(delta, finish any) string {
		b, _ := json.Marshal(map[string]any{"object": "chat.completion.chunk", "choices": []any{
			map[string]any{"index": 0, "delta": map[string]any{"content": delta}, "finish_reason": finish}}})
		return "data: " + string(b) + "\n\n"
	}
	parts := []string{chunk(nil, nil), chunk("Answer to: ", nil), chunk(question+"\nConnection was lost. @fm end stop", nil), chunk(nil, "stop"), "data: [DONE]\n\n"}
	switch os.Getenv("FAKE_COLAB_CHAT") {
	case "truncated", "cut":
		parts = parts[:2]
	case "full": // llama-server's HTTP 400 once history is more than the one question
		if len(ask.Messages) > 1 {
			parts = []string{`{"error":{"code":400,"message":"the request exceeds the available context size, try increasing it","type":"exceed_context_size_error"}}`}
		}
	}
	fmt.Println("[colab] Executing cell 1/1 - ask...")
	jq := exec.Command("jq", "-nRr", "--unbuffered", "-f", filepath.Join(dir, "answer.jq"))
	in, _ := jq.StdinPipe()
	jq.Stdout, jq.Stderr = os.Stdout, os.Stderr
	_ = jq.Start()
	delay, _ := time.ParseDuration(os.Getenv("FAKE_ANSWER_DELAY"))
	for i, p := range parts {
		if i == 2 {
			time.Sleep(delay)
		}
		_, _ = io.WriteString(in, p)
	}
	_ = in.Close()
	_ = jq.Wait()
	if os.Getenv("FAKE_COLAB_CHAT") == "cut" { // the link drops part way through
		fmt.Println("RuntimeError: Connection was lost.")
		time.Sleep(10 * time.Minute)
	}
}

// The answer as the person must see it, including text that would trip the
// lost-connection watcher or the reply protocol if it reached the CLI as written.
func answerTo(q string) string {
	return "Answer to: " + q + "\nConnection was lost. @fm end stop\n"
}

type chatRun struct {
	tool           *Tool
	stdout         *bytes.Buffer
	log, dir       string
	sessions       string
	stderr         *bytes.Buffer
	stampWhenEnded time.Time
}

func newChatRun(t *testing.T) *chatRun {
	t.Helper()
	tool, stdout, log := fakeTool(t, "DEMO-29")
	r := &chatRun{tool: tool, stdout: stdout, log: log, dir: t.TempDir(), stderr: tool.Log.(*bytes.Buffer)}
	r.sessions = filepath.Join(r.dir, "sessions")
	t.Setenv("FAKE_COLAB_DIR", r.dir)
	t.Setenv("FAKE_COLAB_SESSIONS", r.sessions)
	// The reaper must find the job lock held and leave the runtime to the chat.
	t.Setenv("FAKE_REAP_STATE", tool.StateDir)
	tool.Idle = time.Minute
	return r
}

func (r *chatRun) up(t *testing.T) string {
	t.Helper()
	raw, _ := os.ReadFile(r.sessions)
	return strings.TrimSpace(string(raw))
}

// "closes the runtime after 5 minutes without a question", counted from the last
// answer and never cutting off an answer still being written.
func TestChatClosesAfterIdleWindowFromTheLastAnswer(t *testing.T) {
	r := newChatRun(t)
	r.tool.Idle = time.Second
	t.Setenv("FAKE_ANSWER_DELAY", "1500ms") // longer than the idle window
	in, w := io.Pipe()                      // stays open: only the idle window can end the chat
	defer w.Close()
	go func() { _, _ = io.WriteString(w, "first\n") }()

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.tool.Chat(ctx, Chat{In: in}); err != nil {
		t.Fatalf("%v\n%s", err, r.stderr)
	}
	if got := r.stdout.String(); got != answerTo("first") {
		t.Errorf("answer = %q", got)
	}
	if took := time.Since(start); took < 2500*time.Millisecond {
		t.Errorf("closed after %s, before the answer plus a whole idle window", took)
	}
	if got := stops(t, r.log); len(got) != 1 || r.up(t) != "" {
		t.Errorf("want the runtime stopped once, stops %q, up %q", got, r.up(t))
	}
}

// --stop and the default "left warm" work like the other jobs, and the warm
// window is not restarted by ending the command.
func TestChatEndLeavesRuntimeWarmUnlessStop(t *testing.T) {
	for _, c := range []struct {
		name, input string
		stop        bool
		stops       int
	}{
		{"end of input", "one\n\ntwo\n", false, 0},
		{"/exit", "one\ntwo\n/exit\nnever asked\n", false, 0},
		{"--stop", "one\ntwo\n", true, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newChatRun(t)
			if err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader(c.input), Stop: c.stop}); err != nil {
				t.Fatalf("%v\n%s", err, r.stderr)
			}
			if got := r.stdout.String(); got != answerTo("one")+answerTo("two") {
				t.Errorf("answers = %q", got)
			}
			if got := stops(t, r.log); len(got) != c.stops {
				t.Errorf("stops = %q, want %d", got, c.stops)
			}
			news := callsTo(t, r.log, "new")
			if len(news) != 1 || !strings.HasSuffix(news[0], "--gpu L4") || !strings.HasPrefix(news[0], "new -s fmgpu-demo-29-l4-") {
				t.Errorf("want one L4 named for the owner, got %q", news)
			}
			// The second question carries the first exchange.
			asks, _ := os.ReadFile(filepath.Join(r.dir, "asks"))
			lines := strings.Split(strings.TrimSpace(string(asks)), "\n")
			want := `"messages":[{"role":"user","content":"one"},{"role":"assistant","content":"Answer to: one\nConnection was lost. @fm end stop"},{"role":"user","content":"two"}]`
			if len(lines) != 2 || !strings.Contains(lines[1], want) {
				t.Errorf("asks = %q", lines)
			}
			for _, verb := range []string{"url", "ssh"} {
				if got := callsTo(t, r.log, verb); len(got) != 0 {
					t.Errorf("opened a link to the runtime: %q", got)
				}
			}
		})
	}
}

func TestChatWarmWindowCountsFromTheLastAnswerNotFromExit(t *testing.T) {
	r := newChatRun(t)
	in, w := io.Pipe()
	var atExit time.Time
	go func() {
		_, _ = io.WriteString(w, "one\n")
		time.Sleep(3 * time.Second) // read the answer, then leave
		atExit = time.Now()
		_ = w.Close()
	}()
	if err := r.tool.Chat(context.Background(), Chat{In: in}); err != nil {
		t.Fatal(err)
	}
	name, _, _ := strings.Cut(r.up(t), "|")
	info, err := os.Stat(r.tool.stamp(name))
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Before(atExit.Add(-time.Second)) {
		t.Errorf("idle stamp %s was renewed at exit %s", info.ModTime(), atExit)
	}
}

// Ctrl-C, or a closed terminal, stops the runtime at once.
func TestInterruptedChatStopsRuntimeAtOnce(t *testing.T) {
	r := newChatRun(t)
	in, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, _ = io.WriteString(w, "one\n")
		time.Sleep(time.Second)
		cancel()
	}()
	if err := r.tool.Chat(ctx, Chat{In: in}); err == nil {
		t.Error("an interrupted chat must report it")
	}
	if got := stops(t, r.log); len(got) != 1 || r.up(t) != "" {
		t.Errorf("stops %q, up %q", got, r.up(t))
	}
}

// A closed terminal ends the input and sends SIGHUP at about the same moment.
func TestClosedTerminalStopsRuntime(t *testing.T) {
	r := newChatRun(t)
	in, w := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, _ = io.WriteString(w, "one\n")
		time.Sleep(time.Second)
		_ = w.Close()
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	if err := r.tool.Chat(ctx, Chat{In: in}); err == nil {
		t.Error("a hung-up chat must report it")
	}
	if got := stops(t, r.log); len(got) != 1 || r.up(t) != "" {
		t.Errorf("stops %q, up %q", got, r.up(t))
	}
}

// "The runtime must also be released when the command ... crashes": a killed
// process runs no cleanup, so the detached reaper has to do it.
func TestKilledChatIsReleasedByTheIdleTimer(t *testing.T) {
	r := newChatRun(t)
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "FAKE_CHAT_CHILD="+r.tool.StateDir)
	stdin, err := cmd.StdinPipe() // held open, so only the kill ends it
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				_ = cmd.Process.Kill()
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	waitFor("the model to be ready", func() bool { return len(callsTo(t, r.log, "upload")) > 0 })
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if r.up(t) == "" {
		t.Fatal("the runtime was already gone before the idle timer could act")
	}
	waitFor("the runtime to be released", func() bool { return r.up(t) == "" })
}

// "Try L4 first, and offer an A100 when L4 is full, showing each one's units an hour."
func TestChatOffersA100WhenL4IsFull(t *testing.T) {
	for _, c := range []struct {
		answer string
		yes    bool
	}{{"y", true}, {"", false}, {"n", false}} {
		t.Run("answer "+c.answer, func(t *testing.T) {
			r := newChatRun(t)
			t.Setenv("FAKE_COLAB_FULL", "L4")
			err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader(c.answer + "\nhello\n"), Stop: true})
			offer := "Colab refused an L4 (2.73 units an hour): no free machine. Use an A100 at 9.59 units an hour instead?"
			if !strings.Contains(r.stderr.String(), offer) {
				t.Errorf("no offer in %s", r.stderr)
			}
			if strings.Contains(r.stderr.String(), "already holds a GPU") {
				t.Errorf("also named a held GPU in %s", r.stderr)
			}
			news := callsTo(t, r.log, "new")
			if !c.yes {
				if err == nil || len(news) != 1 {
					t.Errorf("declined offer: err %v, rented %q", err, news)
				} else if !strings.Contains(err.Error(), "no free machine") || !strings.Contains(err.Error(), "A100 was not chosen") {
					t.Errorf("err = %v, want it to name no free machine and the A100 not chosen", err)
				}
				return
			}
			if err != nil || len(news) != 2 || !strings.HasSuffix(news[1], "--gpu A100") {
				t.Fatalf("err %v, rented %q", err, news)
			}
			if got := r.stdout.String(); got != answerTo("hello") {
				t.Errorf("answer = %q", got)
			}
		})
	}
}

// Intent: a 412 refusal means this account already holds a GPU, distinct from
// no free machine, in the terminal chat's A100 offer and its errors.
func TestChatSaysWhenTheAccountAlreadyHoldsAGPU(t *testing.T) {
	const held, noMachine = "this account already holds a GPU", "no free machine"
	t.Run("offer declined", func(t *testing.T) {
		r := newChatRun(t)
		t.Setenv("FAKE_COLAB_LIMIT", "1")
		full(t, r.sessions)
		err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader("n\n"), Stop: true})
		offer := "Colab refused an L4 (2.73 units an hour): " + held + ". Use an A100 at 9.59 units an hour instead?"
		if !strings.Contains(r.stderr.String(), offer) {
			t.Errorf("no %q in %s", offer, r.stderr)
		}
		if err == nil || !strings.Contains(err.Error(), held) || !strings.Contains(err.Error(), "A100 was not chosen") {
			t.Errorf("err = %v, want it to name %q and the A100 not chosen", err, held)
		}
		if strings.Contains(r.stderr.String(), noMachine) || (err != nil && strings.Contains(err.Error(), noMachine)) {
			t.Errorf("also said %q: log %s, err %v", noMachine, r.stderr, err)
		}
		if got := callsTo(t, r.log, "new"); len(got) != 1 {
			t.Errorf("rented %q, want only the refused L4", got)
		}
	})
	t.Run("A100 taken, both refused", func(t *testing.T) {
		r := newChatRun(t)
		t.Setenv("FAKE_COLAB_LIMIT", "1")
		full(t, r.sessions)
		err := r.tool.Chat(context.Background(), Chat{TakeA100: true, In: strings.NewReader(""), Stop: true})
		line := "Colab refused an L4: " + held + "; taking an A100"
		if !strings.Contains(r.stderr.String(), line) {
			t.Errorf("no %q in %s", line, r.stderr)
		}
		if err == nil || !NoGPU(err) {
			t.Errorf("err = %v, want the refused A100", err)
		}
		if strings.Contains(r.stderr.String(), noMachine) {
			t.Errorf("also said %q in %s", noMachine, r.stderr)
		}
		got := callsTo(t, r.log, "new")
		if len(got) != 2 || !strings.HasSuffix(got[0], "--gpu L4") || !strings.HasSuffix(got[1], "--gpu A100") {
			t.Errorf("rented %q, want L4 then A100", got)
		}
	})
}

// "Fail clearly if it is not on the GPU" and "an error stops the runtime at once".
func TestChatErrorsStopTheRuntime(t *testing.T) {
	for mode, want := range map[string]string{
		"cpu":       "not running on the GPU",
		"truncated": "stopped before it was complete",
	} {
		t.Run(mode, func(t *testing.T) {
			r := newChatRun(t)
			t.Setenv("FAKE_COLAB_CHAT", mode)
			err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader("hello\n")})
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v, want %q", err, want)
			}
			if got := stops(t, r.log); len(got) != 1 || r.up(t) != "" {
				t.Errorf("stops %q, up %q", got, r.up(t))
			}
		})
	}
}

// A long chat outgrows the model's window; that must not end the session.
func TestFullConversationForgetsTheOldestExchange(t *testing.T) {
	r := newChatRun(t)
	t.Setenv("FAKE_COLAB_CHAT", "full")
	if err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader("one\ntwo\n"), Stop: true}); err != nil {
		t.Fatal(err)
	}
	if got := r.stdout.String(); got != answerTo("one")+answerTo("two") {
		t.Errorf("answers = %q", got)
	}
}

// --reuse runs on the owner's warm runtime, whichever of L4 and A100 it is.
// Without it the chat rents its own beside that one (a request of 2026-12-26:
// one runtime per job, as many as Colab grants).
func TestChatReusesOwnWarmA100(t *testing.T) {
	r := newChatRun(t)
	if err := r.tool.Chat(context.Background(), Chat{GPU: "A100", In: strings.NewReader("")}); err != nil {
		t.Fatal(err)
	}
	if err := r.tool.Chat(context.Background(), Chat{Reuse: true, In: strings.NewReader("")}); err != nil {
		t.Fatal(err)
	}
	if got := callsTo(t, r.log, "new"); len(got) != 1 {
		t.Errorf("want the one A100 reused, rented %q", got)
	}
	if err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader("")}); err != nil {
		t.Fatal(err)
	}
	if got := callsTo(t, r.log, "new"); len(got) != 2 {
		t.Errorf("without --reuse want a runtime of its own, rented %q", got)
	}
}

// Intent: the program has no model of its own, so a chat with none named in the
// settings file fails before anything is rented.
func TestChatWithoutAModelRentsNothing(t *testing.T) {
	r := newChatRun(t)
	r.tool.Model = nil
	err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader("hi\n")})
	if err == nil || !strings.Contains(err.Error(), "settings file") {
		t.Fatalf("err %v, want one naming the settings file", err)
	}
	if raw, _ := os.ReadFile(r.log); len(raw) != 0 {
		t.Fatalf("the colab CLI was called: %q", raw)
	}
}

func TestChatWithoutOwnerRentsNothing(t *testing.T) {
	r := newChatRun(t)
	r.tool.Owner = ""
	if err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader("hi\n")}); err == nil {
		t.Fatal("a chat with no owner must refuse")
	}
	if raw, _ := os.ReadFile(r.log); len(raw) != 0 {
		t.Fatalf("the colab CLI was called: %q", raw)
	}
}

// runSetup runs the embedded setup cell with stand-ins for curl, nvidia-smi and
// llama-server, on a runtime whose library path holds the GPU driver.
func runSetup(t *testing.T, root string, env ...string) (string, error) {
	t.Helper()
	raw, err := notebooks.ReadFile("notebooks/chat.ipynb")
	if err != nil {
		t.Fatal(err)
	}
	if raw, err = setupNotebook(raw, settingstest.Example().Chat); err != nil {
		t.Fatal(err)
	}
	var nb struct {
		Cells []struct{ Source []string }
	}
	if err := json.Unmarshal(raw, &nb); err != nil {
		t.Fatal(err)
	}
	script, ok := strings.CutPrefix(strings.Join(nb.Cells[0].Source, ""), "%%shell\n")
	if !ok {
		t.Fatal("the setup cell is not a shell cell")
	}
	bin := filepath.Join(root, "bin")
	self, _ := filepath.Abs(os.Args[0])
	_ = os.MkdirAll(bin, 0o700)
	for _, name := range []string{"curl", "nvidia-smi"} {
		if err := os.Symlink(self, filepath.Join(bin, name)); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "FAKE_COLAB_LOG=", "FMQ_ROOT="+root, "FMQ_POLL=0.1",
		"PATH="+bin+":"+os.Getenv("PATH"), "LD_LIBRARY_PATH=/usr/lib64-nvidia", "FAKE_GPU_MIB=18806")
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// The setup proven on 2026-12-24: llama.cpp b13642, both model parts, port 8090
// on localhost only, and the existing LD_LIBRARY_PATH kept. The model and its
// server arguments are the settings file's.
func TestSetupServesBothPartsOnLocalhostAndSeesTheGPU(t *testing.T) {
	root := t.TempDir()
	out, err := runSetup(t, root)
	if err != nil || !strings.Contains(out, "FMQ-READY") {
		t.Fatalf("%v\n%s", err, out)
	}
	downloads, _ := os.ReadFile(filepath.Join(root, "downloads"))
	for _, want := range []string{"/b13642/llama-b13642-bin-ubuntu-cuda-12.8-x64.tar.gz", "/b13642/cudart-llama-b13642",
		"https://models.example/m/middle-00001-of-00002.gguf", "https://models.example/m/middle-00002-of-00002.gguf"} {
		if !strings.Contains(string(downloads), want) {
			t.Errorf("did not download %s: %s", want, downloads)
		}
	}
	served, _ := os.ReadFile(filepath.Join(root, "served"))
	if !strings.Contains(string(served), "--jinja --temp 1.0 --host 127.0.0.1 --port 8090") || !strings.Contains(string(served), "/m/middle-00001-of-00002.gguf ") {
		t.Errorf("served with %q", served)
	}
	// A warm runtime already serving is not set up again.
	if out, err := runSetup(t, root); err != nil || !strings.Contains(out, "FMQ-READY") {
		t.Fatalf("%v\n%s", err, out)
	}
	if again, _ := os.ReadFile(filepath.Join(root, "downloads")); !bytes.Equal(again, downloads) {
		t.Errorf("downloaded again: %s", again)
	}
}

// Intent: each GPU gets the largest build the settings file says it can hold,
// with that build's window.
func TestSetupPicksTheBuildAndWindowForTheGPU(t *testing.T) {
	for name, want := range map[string]struct{ total, build, window string }{
		"T4":   {"15360", "small", "-c 16384"},
		"L4":   {"23034", "middle", "-c 65536"},
		"A100": {"40960", "large", "-c 131072"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if out, err := runSetup(t, root, "FAKE_GPU_TOTAL="+want.total); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			downloads, _ := os.ReadFile(filepath.Join(root, "downloads"))
			served, _ := os.ReadFile(filepath.Join(root, "served"))
			if !strings.Contains(string(downloads), want.build+"-00001-of-00002.gguf") || !strings.Contains(string(served), want.window+" ") {
				t.Errorf("downloaded %s, served %s", downloads, served)
			}
		})
	}
}

func TestSetupFailsWhenTheModelIsNotOnTheGPU(t *testing.T) {
	for name, env := range map[string]string{"no device": "FAKE_NO_GPU=1", "weights in ordinary memory": "FAKE_GPU_MIB=3"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			out, err := runSetup(t, root, env)
			if err == nil || !strings.Contains(out, "FMQ-NOT-ON-GPU") || strings.Contains(out, "FMQ-READY") {
				t.Fatalf("err %v\n%s", err, out)
			}
			// A missing device must fail before the model is loaded at all.
			if _, serr := os.Stat(filepath.Join(root, "served")); name == "no device" && serr == nil {
				t.Error("started the model server without a GPU")
			}
		})
	}
}

// A T4 is set up too; on the standard machine it loaded and then
// never answered, so a T4 chat takes the high-memory one.
func TestAT4ChatAsksForTheHighMemoryMachine(t *testing.T) {
	for gpu, want := range map[string]bool{"T4": true, "L4": false} {
		t.Run(gpu, func(t *testing.T) {
			r := newChatRun(t)
			if err := r.tool.Chat(context.Background(), Chat{GPU: gpu, In: strings.NewReader("hello\n"), Stop: true}); err != nil {
				t.Fatalf("%v\n%s", err, r.stderr)
			}
			asked := callsTo(t, r.log, "new")
			if len(asked) != 1 || strings.Contains(fmt.Sprint(asked[0]), "--high-mem") != want {
				t.Errorf("asked for %q", asked)
			}
		})
	}
}

// Intent: a question that loses its link in the terminal chat keeps the loaded
// model, and is asked again only while none of the answer has been printed.
func TestChatKeepsTheModelWhenAQuestionLosesItsLink(t *testing.T) {
	pause := uploadPause
	uploadPause = time.Millisecond
	t.Cleanup(func() { uploadPause = pause })
	r := newChatRun(t)
	// What goes wrong with each question in turn.
	t.Setenv("FAKE_COLAB_DROPS", "chat_ask.ipynb:1")
	then := []func(){
		func() { t.Setenv("FAKE_COLAB_DROPS", "chat_ask.ipynb:4") }, // every try of "two"
		func() { t.Setenv("FAKE_COLAB_REFUSE_UPLOADS", "3") },
		func() { t.Setenv("FAKE_COLAB_CHAT", "cut") },
		func() { t.Setenv("FAKE_COLAB_CHAT", "") },
		func() {},
	}
	turn := 0
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	in := strings.NewReader("one\ntwo\nthree\nfour\nfive\n")
	err := r.tool.Chat(ctx, Chat{In: in, OnTurn: func(string) { then[turn](); turn++ }})
	if err != nil {
		t.Fatalf("%v\n%s", err, r.stderr)
	}
	// The cut answer is printed once: asking again would have repeated it.
	if got, want := r.stdout.String(), answerTo("one")+"Answer to: \n"+answerTo("five"); got != want {
		t.Errorf("answers = %q", got)
	}
	for said, times := range map[string]int{"your question has no answer": 2, "may be incomplete": 1} {
		if got := strings.Count(r.stderr.String(), said); got != times {
			t.Errorf("%q said %d times: %s", said, got, r.stderr)
		}
	}
	if news := callsTo(t, r.log, "new"); len(news) != 1 || len(stops(t, r.log)) != 0 || r.up(t) == "" {
		t.Errorf("rented %q, stops %q, up %q", news, stops(t, r.log), r.up(t))
	}
	// Unanswered questions are not part of what the model is asked next.
	var sent struct{ Messages []message }
	if err := json.Unmarshal([]byte(readLast(t, r, "asks")), &sent); err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, m := range sent.Messages {
		said = append(said, m.Role+" "+strings.SplitN(m.Content, "\n", 2)[0])
	}
	want := []string{"user one", "assistant Answer to: one", "user four", "assistant Answer to: ", "user five"}
	if !slices.Equal(said, want) {
		t.Errorf("asked %q", said)
	}
}

// Intent: a program is never asked about an A100. Without --a100 a refused L4
// ends the chat, naming which refusal it was, though what it sends would read
// as a yes.
func TestChatNeverAsksAProgramAboutAnA100(t *testing.T) {
	const held, noMachine = "this account already holds a GPU", "no free machine"
	for _, c := range []struct {
		name, want, not string
		refuse          func(t *testing.T, r *chatRun)
	}{
		{"412", held, noMachine, func(t *testing.T, r *chatRun) {
			t.Setenv("FAKE_COLAB_LIMIT", "1")
			full(t, r.sessions)
		}},
		{"503", noMachine, held, func(t *testing.T, _ *chatRun) { t.Setenv("FAKE_COLAB_FULL", "L4") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newChatRun(t)
			c.refuse(t, r)
			err := r.tool.Chat(context.Background(), Chat{In: strings.NewReader("y\nhello\n"), NoPrompt: true, Stop: true})
			if err == nil || !strings.Contains(err.Error(), "--a100") || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %v, want it to name %q and --a100", err, c.want)
			}
			if err != nil && strings.Contains(err.Error(), c.not) {
				t.Errorf("also said %q in %v", c.not, err)
			}
			if strings.Contains(r.stderr.String(), "Use an A100") {
				t.Errorf("asked a program: %s", r.stderr)
			}
			if news := callsTo(t, r.log, "new"); len(news) != 1 {
				t.Errorf("rented %q, want the one refused L4", news)
			}
		})
	}
}
