package fleetstats

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// logLine is a line of a Claude or a Pi session log. A message that reaches a
// Claude session in the middle of a turn is written as an attachment line.
type logLine struct {
	Type       string    `json:"type"`
	UUID       string    `json:"uuid"`
	Timestamp  time.Time `json:"timestamp"`
	Attachment struct {
		Type   string          `json:"type"`
		Prompt json.RawMessage `json:"prompt"`
	} `json:"attachment"`
	Message struct {
		Role    string          `json:"role"`
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
		Usage   *struct {
			In         int64 `json:"input_tokens"`
			Out        int64 `json:"output_tokens"`
			CacheRead  int64 `json:"cache_read_input_tokens"`
			CacheWrite int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type block struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Text string `json:"text"`
	// Input holds a Claude call's arguments, Arguments a Pi call's.
	Input struct {
		FilePath string `json:"file_path"`
	} `json:"input"`
	Arguments struct {
		Path string `json:"path"`
	} `json:"arguments"`
}

// sessionFiles lists a folder's session logs written since the window opened.
func sessionFiles(dir string, since time.Time) []string {
	paths, _ := filepath.Glob(filepath.Join(escapeGlob(dir), "*.jsonl"))
	var out []string
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil || info.ModTime().Before(since) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func escapeGlob(s string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(s)
}

// eachLine calls fn for every line in the window that holds one of the
// needles. Testing the raw bytes first skips decoding most
// of the gigabytes of logs.
func eachLine(path string, since, until time.Time, needles [][]byte, fn func(logLine)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		b, readErr := r.ReadBytes('\n')
		for _, n := range needles {
			if !bytes.Contains(b, n) {
				continue
			}
			var l logLine
			if json.Unmarshal(b, &l) == nil && !l.Timestamp.Before(since) && l.Timestamp.Before(until) {
				fn(l)
			}
			break
		}
		if readErr != nil {
			if readErr.Error() == "EOF" {
				return nil
			}
			return readErr
		}
	}
}

// The wake kinds. They are a fixed list so that no text of a message can
// reach the output through a kind's name.
const (
	WakeReport     = "crew report"
	WakeNotice     = "task and app notice"
	WakeLineWait   = "heavy-run waiting notice"
	WakeAutomation = "automation"
	WakeScheduled  = "other timed notice"
	WakeCaptain    = "captain message"
	WakeOther      = "other wake"
	WakeNone       = "before the first wake"
)

// The app starts each wake message it writes with an invisible separator
// before the marker, which tells it from text that only quotes the marker.
var wakeMarker = regexp.MustCompile("\u2063FIRSTMATE_OP: v1 (wake crewmate-report|wake agent|wake scheduled|user captain|wake )")

// wakeKind names what woke the first mate. A message carrying several wakes
// counts as its last one.
func wakeKind(text string) (string, bool) {
	all := wakeMarker.FindAllStringSubmatchIndex(text, -1)
	if all == nil {
		return "", false
	}
	m := all[len(all)-1]
	rest := text[m[1]:]
	if len(rest) > 200 {
		rest = rest[:200]
	}
	switch text[m[2]:m[3]] {
	case "wake crewmate-report":
		return WakeReport, true
	case "wake agent":
		return WakeNotice, true
	case "user captain":
		return WakeCaptain, true
	case "wake scheduled":
		switch {
		case strings.Contains(rest, "[fm-op] scheduled by automation "):
			return WakeAutomation, true
		case strings.Contains(rest, "a heavy run of task ") && strings.Contains(rest, " has waited "):
			return WakeLineWait, true
		}
		return WakeScheduled, true
	}
	return WakeOther, true
}

// Wake is what one kind of wake cost the first mate.
type Wake struct {
	Wakes, Calls int
	Tokens       int64
}

// FirstMateWakes books each model call in the logs to the wake before it in
// the same session. A resumed session repeats its history, so lines and
// calls already seen count once.
func FirstMateWakes(dir string, since, until time.Time) (map[string]Wake, error) {
	type call struct {
		kind   string
		tokens int64
	}
	calls := map[string]call{}
	seen := map[string]bool{}
	kinds := map[string]Wake{}
	for _, path := range sessionFiles(dir, since) {
		kind := WakeNone
		err := eachLine(path, since, until, [][]byte{[]byte(`"usage"`), []byte("FIRSTMATE_OP")}, func(l logLine) {
			var woke json.RawMessage
			switch {
			case l.Type == "user":
				woke = l.Message.Content
			case l.Type == "attachment" && l.Attachment.Type == "queued_command":
				woke = l.Attachment.Prompt
			}
			if woke != nil {
				k, ok := wakeKind(messageText(woke))
				if !ok {
					return
				}
				kind = k
				if !seen[l.UUID] {
					seen[l.UUID] = true
					w := kinds[kind]
					w.Wakes++
					kinds[kind] = w
				}
				return
			}
			u := l.Message.Usage
			if l.Type != "assistant" || u == nil {
				return
			}
			c, ok := calls[l.Message.ID]
			if !ok {
				c.kind = kind
			}
			// A call is written once per content block; the last has its
			// final output count.
			c.tokens = max(c.tokens, u.In+u.Out+u.CacheRead+u.CacheWrite)
			calls[l.Message.ID] = c
		})
		if err != nil {
			return nil, err
		}
	}
	for _, c := range calls {
		w := kinds[c.kind]
		w.Calls++
		w.Tokens += c.tokens
		kinds[c.kind] = w
	}
	return kinds, nil
}

// messageText joins a message's own text. Tool results are left out: they
// can repeat a wake message that a command read.
func messageText(content json.RawMessage) string {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

var pictureExt = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".webp": true}

// PicturesRead counts the calls that read a picture file in one task's logs.
// found is false when this computer has no log of the task for the window.
func PicturesRead(dir string, since, until time.Time) (n int, found bool, err error) {
	seen := map[string]bool{}
	paths := sessionFiles(dir, since)
	for _, path := range paths {
		err := eachLine(path, since, until, [][]byte{[]byte(`"tool_use"`), []byte(`"toolCall"`)}, func(l logLine) {
			var blocks []block
			if json.Unmarshal(l.Message.Content, &blocks) != nil {
				return
			}
			for _, b := range blocks {
				var file string
				switch {
				case l.Type == "assistant" && b.Type == "tool_use" && b.Name == "Read":
					file = b.Input.FilePath
				case l.Message.Role == "assistant" && b.Type == "toolCall" && b.Name == "read":
					file = b.Arguments.Path
				}
				if !seen[b.ID] && pictureExt[strings.ToLower(filepath.Ext(file))] {
					seen[b.ID] = true
					n++
				}
			}
		})
		if err != nil {
			return 0, false, err
		}
	}
	return n, len(paths) > 0, nil
}
