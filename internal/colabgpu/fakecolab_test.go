package colabgpu

import (
	"cmp"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// fakeColab answers one colab CLI call for the test binary (see TestMain).
//
// Runtimes live in the file named by FAKE_COLAB_SESSIONS, one "name|GPU" per
// line, so "new" and "stop" change what "sessions" lists, as on the real
// account. Without that variable "sessions" lists three runtimes this tool
// started (two owners and one from before owners existed) and one notebook it did not.
//
// FAKE_COLAB_LIMIT is the most runtimes an account may hold; "new" past it is
// refused. FAKE_COLAB_RUN names a file "exec" waits for.
//
// FAKE_COLAB_EXEC=lost makes "exec" behave as the render reported in 2026-12: it
// prints "RuntimeError: Connection was lost." and then keeps running without
// output until it is killed.
func fakeColab(args []string) {
	// Account 2's calls are "--auth adc --config LIST ...": that list is its
	// account's runtimes, and like the real CLI it needs the sign-in file.
	if args[0] == "--auth" {
		if _, err := os.Stat(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS")); err != nil {
			fmt.Println("No valid default credentials found.")
			os.Exit(1)
		}
		_ = os.Setenv("FAKE_COLAB_SESSIONS", args[3])
		if balance := os.Getenv("FAKE_COLAB_BALANCE2"); balance != "" {
			_ = os.Setenv("FAKE_COLAB_BALANCE", balance)
		}
		args = args[4:]
	}
	switch args[0] {
	case "sessions":
		path := os.Getenv("FAKE_COLAB_SESSIONS")
		if path == "" {
			fmt.Print("[fmgpu-demo-159-l4-1700000000] Colab | Hardware: L4\n[fmgpu-app-89-l4-1700000001] Colab | Hardware: L4\n[fmgpu-l4-1700000002] Colab | Hardware: L4\n[my-notebook] Colab | Hardware: T4\n")
			return
		}
		raw, _ := os.ReadFile(path)
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if name, gpu, ok := strings.Cut(line, "|"); ok {
				fmt.Printf("[%s] Colab | Hardware: %s\n", name, gpu)
			}
		}
	case "usage":
		fmt.Printf("Current balance: %s compute units\nUsage rate: 0.00/hr\nActive assignments: 0\n", cmp.Or(os.Getenv("FAKE_COLAB_BALANCE"), "145.47"))
	case "new": // new -s NAME [--gpu GPU]; without --gpu it is a CPU runtime
		holdUntil("FAKE_COLAB_GRANT")
		if len(args) < 5 {
			args = append(args[:3:3], "--gpu", "CPU")
		}
		if strings.Contains(os.Getenv("FAKE_COLAB_FULL"), args[4]) {
			// The CLI's words when Colab had no free machine, 2026-12-24.
			fmt.Printf("[colab] Creating session '%s'...\n[colab] Backend returned HTTP 503 while allocating %s. If this is a newly entitled or first-time Colab account, open https://colab.research.google.com/ once in a browser to accept the Colab Terms of Service. Otherwise, capacity for this runtime may be temporarily unavailable; wait and retry, try another accelerator, or check `colab sessions`.\n", args[2], args[4])
			os.Exit(1)
		}
		if limit, _ := strconv.Atoi(os.Getenv("FAKE_COLAB_LIMIT")); limit > 0 && sessionCount() >= limit {
			// The CLI's words when an account had all the runtimes it may, 2026-12-26.
			fmt.Printf("[colab] Creating session '%s'...\n[colab] Allocation refused (precondition failed). This can mean too many active sessions, or a temporary usage or capacity limit for the requested runtime. Run `colab stop` to free up a session, wait and retry, or try a different accelerator.\n", args[2])
			os.Exit(1)
		}
		appendSession(args[2], args[4])
	case "stop": // stop -s NAME
		removeSession(args[2])
	case "upload": // upload -s NAME LOCAL REMOTE
		if filepath.Base(args[4]) == "ask.json" {
			fakeRefusedUpload()
		}
		if marker := os.Getenv("FAKE_COLAB_REFUSE_ONCE"); marker != "" {
			if _, err := os.Stat(marker); err != nil {
				_ = os.WriteFile(marker, nil, 0o600)
				fmt.Println("[colab] Upload failed: 503 Server Error")
				os.Exit(1)
			}
		}
		fakeUpload(args[3], args[4])
	case "exec": // exec -s NAME -f NOTEBOOK --timeout S
		holdUntil("FAKE_COLAB_RUN")
		fakeDroppedLink(filepath.Base(args[4]))
		switch filepath.Base(args[4]) {
		case "chat.ipynb":
			fakeLoad()
		case "chat_ask.ipynb":
			fakeAnswer()
		case "chat_api.ipynb":
			fakeAPIAnswer(args[4])
		case "test.ipynb":
			fakeTests()
		}
		if os.Getenv("FAKE_COLAB_EXEC") == "lost" {
			fmt.Println("RuntimeError: Connection was lost.")
			time.Sleep(10 * time.Minute)
		}
	case "download": // download -s NAME REMOTE LOCAL
		_ = os.WriteFile(args[len(args)-1], []byte("out"), 0o600)
	}
}

// fakeTests answers a test run as the cell does, with FAKE_TEST_EXIT as the
// command's exit status; "none" is a runtime that never reports one.
func fakeTests() {
	fmt.Println("[colab] Executing cell 1/1...")
	fmt.Println("@fm line " + base64.StdEncoding.EncodeToString([]byte("ok  example.com/pkg")))
	if code := cmp.Or(os.Getenv("FAKE_TEST_EXIT"), "0"); code != "none" {
		fmt.Println("@fm exit " + code + " " + cmp.Or(os.Getenv("FAKE_TEST_STAGE"), "tests"))
	}
}

// holdUntil blocks the call while env names a file that does not exist yet, so a
// test can look at the server during it.
func holdUntil(env string) {
	for file := os.Getenv(env); file != ""; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(file); err == nil {
			return
		}
	}
}

func sessionCount() int {
	raw, _ := os.ReadFile(os.Getenv("FAKE_COLAB_SESSIONS"))
	return strings.Count(string(raw), "|")
}

func appendSession(name, gpu string) {
	path := os.Getenv("FAKE_COLAB_SESSIONS")
	if path == "" {
		return
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	_, _ = fmt.Fprintf(f, "%s|%s\n", name, strings.ToUpper(gpu))
	_ = f.Close()
}

func removeSession(name string) {
	path := os.Getenv("FAKE_COLAB_SESSIONS")
	if path == "" {
		return
	}
	raw, _ := os.ReadFile(path)
	var keep []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line != "" && !strings.HasPrefix(line, name+"|") {
			keep = append(keep, line)
		}
	}
	_ = os.WriteFile(path, []byte(strings.Join(keep, "\n")+"\n"), 0o600)
}
