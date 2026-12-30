package colabgpu

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// "Give me the URL for the API": a program on this computer asks in OpenAI's
// format and gets the model's own reply back, streamed, whole or refused.
func TestAPIRelaysTheModelsReply(t *testing.T) {
	r, w := newServer(t, 5)
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = w.API(server.Listener.Addr().String())
	server.Start()
	t.Cleanup(server.Close)

	post := func(body string) (int, string, string) {
		t.Helper()
		res, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, res.Header.Get("Content-Type"), string(raw)
	}
	question := `{"stream":true,"messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function"}]}`

	// A request to a stopped model starts it and says to come back.
	if code, _, body := post(question); code != http.StatusServiceUnavailable || !strings.Contains(body, "not ready") {
		t.Fatalf("while stopped: %d %s", code, body)
	}
	waitState(t, w, in("ready"))

	code, kind, body := post(question)
	if code != http.StatusOK || kind != "text/event-stream" {
		t.Fatalf("%d %s %s\n%s", code, kind, body, r.stderr)
	}
	if !strings.Contains(body, `"content":"Answer to: "`) || !strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Errorf("stream = %q", body)
	}
	// The coding agent's tools reach the model, with thinking off.
	var sent map[string]any
	if err := json.Unmarshal([]byte(readLast(t, r, "asks")), &sent); err != nil {
		t.Fatal(err)
	}
	if sent["tools"] == nil || sent["chat_template_kwargs"].(map[string]any)["enable_thinking"] != false {
		t.Errorf("sent %v", sent)
	}
	waitState(t, w, in("ready"))

	t.Setenv("FAKE_COLAB_CHAT", "full")
	code, _, body = post(`{"messages":[{"role":"user","content":"a"},{"role":"user","content":"b"}]}`)
	if code != http.StatusBadRequest || !strings.Contains(body, "exceed_context_size_error") {
		t.Errorf("refusal: %d %s", code, body)
	}
}

// The model is for this computer: another site's name or a browser's form post
// reaches nothing and rents nothing.
func TestAPIRefusesOtherOrigins(t *testing.T) {
	_, w := newServer(t, 5)
	api := w.API("127.0.0.1:8474")
	for _, c := range []struct {
		host, kind string
		want       int
	}{
		{"evil.example:8474", "application/json", http.StatusForbidden},
		{"127.0.0.1:8474", "text/plain", http.StatusUnsupportedMediaType},
	} {
		req := httptest.NewRequest("POST", "http://"+c.host+"/v1/chat/completions", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", c.kind)
		rec := httptest.NewRecorder()
		api.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s %s: %d", c.host, c.kind, rec.Code)
		}
	}
	waitState(t, w, in("stopped"))
}

// fakeAPIAnswer passes llama-server's reply through the filter the API cell
// itself runs.
func fakeAPIAnswer(notebook string) {
	var cells struct {
		Cells []struct{ Source []string }
	}
	raw, _ := os.ReadFile(notebook)
	_ = json.Unmarshal(raw, &cells)
	_, filter, _ := strings.Cut(strings.Join(cells.Cells[0].Source, ""), "jq -Rr --unbuffered '")
	// llama-server sends a ":" comment after 30 silent seconds, which a long
	// prompt makes it do before the answer's first event.
	reply := ":\n\ndata: {\"choices\":[{\"delta\":{\"content\":\"Answer to: \"}}]}\r\n\r\ndata: [DONE]\r\n\r\n"
	if os.Getenv("FAKE_COLAB_CHAT") == "full" {
		reply = `{"error":{"code":400,"type":"exceed_context_size_error"}}`
	}
	fmt.Println("[colab] Executing cell 1/1 - api...")
	jq := exec.Command("jq", "-Rr", "--unbuffered", strings.TrimSuffix(filter, "'"))
	jq.Stdin, jq.Stdout, jq.Stderr = strings.NewReader(reply), os.Stdout, os.Stderr
	_ = jq.Run()
}

func readLast(t *testing.T, r *chatRun, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(r.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	return lines[len(lines)-1]
}

// "I don't want to waste the token on retrying again and again": under a
// scheduler one run asks each GPU once, and says why it ended.
func TestOnceAsksEachGPUOnceAndReportsNoGPU(t *testing.T) {
	t.Setenv("FAKE_COLAB_FULL", "L4 A100")
	r, w := newServer(t, 5)
	ended := make(chan error, 1)
	w.Once, w.OnDown = true, func(err error) { ended <- err }
	w.retry = time.Millisecond
	w.Start()
	select {
	case err := <-ended:
		if err == nil || !NoGPU(err) {
			t.Errorf("ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("still asking")
	}
	if news := callsTo(t, r.log, "new"); len(news) != 2 {
		t.Errorf("asked %q", news)
	}
}

// "it should reach you only when the model is up or it fails for a reason
// retrying will not fix": a runtime that dropped during loading on 2026-12-25 is
// asked for again, up to the third time.
func TestALostConnectionIsAskedAgainTwice(t *testing.T) {
	t.Setenv("FAKE_COLAB_EXEC", "lost")
	_, w := newServer(t, 5)
	ended := make(chan error, 1)
	w.Once, w.OnDown = true, func(err error) { ended <- err }
	w.Start()
	var err error
	select {
	case err = <-ended:
	case <-time.After(20 * time.Second):
		t.Fatal("still running")
	}
	count := filepath.Join(t.TempDir(), "lost")
	for i, want := range []bool{false, false, true} {
		if got := Final(err, count); got != want {
			t.Errorf("loss %d final = %v for %v", i+1, got, err)
		}
	}
	if !Final(errors.New("the model is not running on the GPU"), count) {
		t.Error("a model that does not fit is asked again")
	}
}

// fakeRefusedUpload fails the first FAKE_COLAB_REFUSE_UPLOADS uploads counted in
// the "refused" file, in the CLI's words from 2026-12-25.
func fakeRefusedUpload() {
	limit, _ := strconv.Atoi(os.Getenv("FAKE_COLAB_REFUSE_UPLOADS"))
	file := filepath.Join(os.Getenv("FAKE_COLAB_DIR"), "refused")
	seen, _ := os.ReadFile(file)
	if len(seen) >= limit {
		return
	}
	_ = os.WriteFile(file, append(seen, '.'), 0o600)
	fmt.Println("[colab] Upload failed: 503 Server Error: Service Unavailable")
	os.Exit(1)
}

// fakeDroppedLink drops the link the first FAKE_COLAB_DROPS["notebook"] times
// that notebook runs, in the CLI's words from 2026-12-25.
func fakeDroppedLink(notebook string) {
	name, count, _ := strings.Cut(os.Getenv("FAKE_COLAB_DROPS"), ":")
	limit, _ := strconv.Atoi(count)
	file := filepath.Join(os.Getenv("FAKE_COLAB_DIR"), "dropped")
	seen, _ := os.ReadFile(file)
	if name != notebook || len(seen) >= limit {
		return
	}
	_ = os.WriteFile(file, append(seen, '.'), 0o600)
	fmt.Println("RuntimeError: Connection was lost.")
	time.Sleep(10 * time.Minute)
}

// "Connection was lost", while the model loaded and again during an answer: the
// load is tried again, and a lost answer does not cost the loaded model.
func TestADroppedLinkKeepsTheModel(t *testing.T) {
	t.Setenv("FAKE_COLAB_DROPS", "chat.ipynb:1")
	r, w := newServer(t, 5)
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = w.API(server.Listener.Addr().String())
	server.Start()
	t.Cleanup(server.Close)
	w.Start()
	waitState(t, w, in("ready"))
	if err := os.Remove(filepath.Join(r.dir, "dropped")); err != nil {
		t.Fatalf("the load was never dropped: %v", err)
	}

	post := func() (int, string) {
		t.Helper()
		res, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		waitState(t, w, in("ready"))
		return res.StatusCode, string(raw)
	}
	// "502: ... connection to the runtime was lost": one drop costs the caller
	// nothing, and a link that stays down is reported.
	t.Setenv("FAKE_COLAB_DROPS", "chat_api.ipynb:1")
	if code, body := post(); code != http.StatusOK {
		t.Fatalf("on one dropped answer: %d %s\n%s", code, body, r.stderr)
	}
	if err := os.Remove(filepath.Join(r.dir, "dropped")); err != nil {
		t.Fatalf("the answer was never dropped: %v", err)
	}
	t.Setenv("FAKE_COLAB_DROPS", "chat_api.ipynb:3")
	if code, body := post(); code != http.StatusBadGateway || !strings.Contains(body, "lost") {
		t.Fatalf("on the dropped answer: %d %s", code, body)
	}
	if code, body := post(); code != http.StatusOK {
		t.Errorf("the next request: %d %s\n%s", code, body, r.stderr)
	}
}

// "bring the chat back": a refused upload, reported as "502: colab upload", is
// tried again, and never costs the loaded model.
func TestARefusedUploadKeepsTheModelLoaded(t *testing.T) {
	pause := uploadPause
	uploadPause = time.Millisecond
	t.Cleanup(func() { uploadPause = pause })
	r, w := newServer(t, 5)
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = w.API(server.Listener.Addr().String())
	server.Start()
	t.Cleanup(server.Close)
	w.Start()
	waitState(t, w, in("ready"))

	post := func() (int, string) {
		t.Helper()
		res, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(`{"messages":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		waitState(t, w, in("ready"))
		return res.StatusCode, string(raw)
	}

	t.Setenv("FAKE_COLAB_REFUSE_UPLOADS", "2")
	if code, body := post(); code != http.StatusOK {
		t.Fatalf("after two refusals: %d %s\n%s", code, body, r.stderr)
	}
	t.Setenv("FAKE_COLAB_REFUSE_UPLOADS", "5") // two used above, so all three tries fail
	if code, body := post(); code != http.StatusBadGateway || !strings.Contains(body, "503") {
		t.Fatalf("after three refusals: %d %s", code, body)
	}
	if code, body := post(); code != http.StatusOK {
		t.Errorf("the next request: %d %s\n%s", code, body, r.stderr)
	}
}
