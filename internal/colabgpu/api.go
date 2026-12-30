package colabgpu

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// maxAPIRequest holds a coding agent's whole conversation with room to spare for
// the largest window a GPU serves it with.
const maxAPIRequest = 4 << 20

// Call is one OpenAI chat completion request relayed to the model.
type Call struct {
	body []byte
	out  *apiReply
	done chan error
}

// apiReply turns the runtime's "@fm line BASE64" records back into llama-server's
// own reply: an event stream passed on as it arrives, or one JSON body.
type apiReply struct {
	rw        http.ResponseWriter
	line      []byte
	body      bytes.Buffer
	streaming bool
}

func (a *apiReply) Write(p []byte) (int, error) {
	for _, b := range p {
		if b != '\n' {
			a.line = append(a.line, b)
			continue
		}
		fields := strings.Fields(string(a.line))
		a.line = a.line[:0]
		if len(fields) != 3 || fields[0] != "@fm" || fields[1] != "line" {
			continue
		}
		value, err := base64.StdEncoding.DecodeString(fields[2])
		// An event-stream comment is llama-server's keep-alive. It can come before
		// the first "data:" line, which is what marks the reply as a stream.
		if err != nil || bytes.HasPrefix(value, []byte(":")) {
			continue
		}
		if !a.streaming && a.body.Len() == 0 && bytes.HasPrefix(value, []byte("data:")) {
			a.streaming = true
			a.rw.Header().Set("Content-Type", "text/event-stream")
		}
		if !a.streaming {
			a.body.Write(value)
			continue
		}
		// A caller that hung up must not abort the run on the runtime.
		_, _ = fmt.Fprintf(a.rw, "%s\n\n", value)
		_ = http.NewResponseController(a.rw).Flush()
	}
	return len(p), nil
}

// finish sends what was not streamed, with the status llama-server's error names.
func (a *apiReply) finish() error {
	if a.streaming {
		return nil
	}
	var reply struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(a.body.Bytes(), &reply); err != nil {
		return fmt.Errorf("the model server's reply was not readable: %w", err)
	}
	a.rw.Header().Set("Content-Type", "application/json")
	if reply.Error != nil && reply.Error.Code >= 400 {
		a.rw.WriteHeader(reply.Error.Code)
	}
	_, _ = a.rw.Write(a.body.Bytes())
	return nil
}

// The link to a runtime dropped about one request in four on 2026-12-26, so one
// drop is not a reason to fail a request.
const askTries = 3

// linkDropped reports a run that failed on the way to the runtime rather than on
// it: the CLI lost the connection, or ended without saying anything.
func linkDropped(err error, raw string) bool {
	return errors.Is(err, errConnectionLost) || err != nil && strings.TrimSpace(raw) == ""
}

// relay sends one API request to the model on the runtime.
func (t *Tool) relay(ctx context.Context, name, work string, call *Call) error {
	file := filepath.Join(work, "ask.json")
	if err := os.WriteFile(file, call.body, 0o600); err != nil {
		return err
	}
	if err := t.uploadAsk(ctx, name, file); err != nil {
		return err
	}
	var raw string
	var err error
	for try := 1; ; try++ {
		call.out.line = call.out.line[:0]
		raw, err = t.colabTo(ctx, call.out, "exec", "-s", name, "-f", filepath.Join(work, "chat_api.ipynb"), "--timeout", answerSilence)
		// Asking again is safe only while none of the answer has been passed on.
		if ctx.Err() != nil || try == askTries || call.out.streaming || call.out.body.Len() > 0 || !linkDropped(err, raw) {
			break
		}
		t.logf("the link to the runtime dropped before an answer; asking again")
	}
	switch {
	case errors.Is(err, errConnectionLost): // the rest is the CLI's traceback
		return err
	case err != nil:
		return fmt.Errorf("%w: %s", err, tail(raw))
	}
	return call.out.finish()
}

// apiBody turns thinking off unless the caller chose, as the chat does: thinking
// spends the small window and minutes of paid time.
func apiBody(r io.Reader) ([]byte, error) {
	var body map[string]any
	if err := json.NewDecoder(r).Decode(&body); err != nil {
		return nil, err
	}
	if body == nil {
		return nil, fmt.Errorf("not a JSON object")
	}
	if _, ok := body["chat_template_kwargs"]; !ok {
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	}
	return json.Marshal(body)
}

// API is the OpenAI-compatible handler for programs on this computer.
// It shares the server's runtime, idle window and spending limit. host is the only
// Host header answered, so another site's name pointed here is refused.
func (w *Server) API(host string) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(rw, "forbidden", http.StatusForbidden)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			rw.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(rw).Encode(map[string]any{"object": "list", "data": []any{
				map[string]any{"id": w.tool.Model.Model, "object": "model"}}})
		case "POST /v1/chat/completions":
			// A browser page cannot send this type to another origin without a preflight.
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(rw, "send application/json", http.StatusUnsupportedMediaType)
				return
			}
			body, err := apiBody(http.MaxBytesReader(rw, r.Body, maxAPIRequest))
			if err != nil {
				apiError(rw, http.StatusBadRequest, "unreadable request: "+err.Error())
				return
			}
			w.serveCall(rw, r, &Call{body: body, out: &apiReply{rw: rw}, done: make(chan error, 1)})
		default:
			http.NotFound(rw, r)
		}
	})
}

func (w *Server) serveCall(rw http.ResponseWriter, r *http.Request, call *Call) {
	// A request to a stopped model is the same ask as the Start button.
	w.Start()
	w.mu.Lock()
	state, note, calls, ended := w.state, w.note, w.calls, w.ended
	w.mu.Unlock()
	if state != "ready" && state != "answering" {
		if state == "requesting" {
			state = "requesting a GPU"
		}
		apiError(rw, http.StatusServiceUnavailable, strings.TrimSpace("the model is not ready, it is "+state+". "+note))
		return
	}
	select {
	case calls <- call:
	case <-ended:
		apiError(rw, http.StatusServiceUnavailable, "the model stopped")
		return
	case <-r.Context().Done():
		return
	}
	// The run owns rw until it answers.
	if err := <-call.done; err != nil {
		if call.out.streaming {
			panic(http.ErrAbortHandler) // so a cut answer does not read as complete
		}
		apiError(rw, http.StatusBadGateway, redact(err.Error()))
	}
}

func apiError(rw http.ResponseWriter, status int, message string) {
	rw.Header().Set("Content-Type", "application/json")
	if status == http.StatusServiceUnavailable {
		rw.Header().Set("Retry-After", "60")
	}
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(map[string]any{"error": map[string]any{"code": status, "message": message}})
}
