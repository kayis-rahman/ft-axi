package flowwalk

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Browser runs one agent-browser command on the walk's tab and returns what it
// printed.
type Browser func(ctx context.Context, args ...string) (string, error)

// AgentBrowser attaches agent-browser to one tab of a Brave at url and pins the
// session to it. Without the pin, a closed tab would move the session, and the
// clicks that spend credits, to someone else's tab.
func AgentBrowser(ctx context.Context, session, url, tab string) (Browser, error) {
	run := func(ctx context.Context, args ...string) (string, error) {
		// A page that never answers must not hang the run.
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, "agent-browser", append([]string{"--session", session}, args...)...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("agent-browser %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	if _, err := run(ctx, "--cdp", url, "--idle-timeout", "30m", "tab", tab); err != nil {
		return nil, err
	}
	return func(ctx context.Context, args ...string) (string, error) {
		return run(ctx, append([]string{"--pin-tab"}, args...)...)
	}, nil
}

// page is Flow's project page. Flow loads slowly in a hidden tab and drops
// pointer clicks there, so it is read and clicked in the page where that fails.
type page struct {
	run   Browser
	sleep func(context.Context, time.Duration) error
}

func (p page) do(ctx context.Context, args ...string) error {
	_, err := p.run(ctx, args...)
	return err
}

// eval returns the script's value, a string without its quotes.
func (p page) eval(ctx context.Context, script string) (string, error) {
	out, err := p.run(ctx, "eval", script)
	if err != nil {
		return "", err
	}
	out = strings.TrimSpace(out)
	var s string
	if json.Unmarshal([]byte(out), &s) == nil {
		return s, nil
	}
	return out, nil
}

func (p page) number(ctx context.Context, script string) (int, error) {
	out, err := p.eval(ctx, script)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return 0, fmt.Errorf("the page answered %q to a count", out)
	}
	return n, nil
}

var refWord = regexp.MustCompile(`\bref=(e[0-9]+)`)

// ref is the last element whose snapshot line holds want, or "".
func (p page) ref(ctx context.Context, want string) (string, error) {
	out, err := p.run(ctx, "snapshot", "-i")
	if err != nil {
		return "", err
	}
	found := ""
	for _, line := range strings.Split(out, "\n") {
		if m := refWord.FindStringSubmatch(line); m != nil && strings.Contains(line, want) {
			found = "@" + m[1]
		}
	}
	return found, nil
}

func (p page) click(ctx context.Context, want string) error {
	ref, err := p.ref(ctx, want)
	if err != nil {
		return err
	}
	if ref == "" {
		return fmt.Errorf("the Flow page has no %s", want)
	}
	return p.do(ctx, "click", ref)
}

func js(v string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

const removeLoading = `document.querySelectorAll('flow-loading-page').forEach(e=>e.remove())`

// The file chooser of a hidden tab cannot be driven, so the input Flow makes is
// kept in the page, where a file can be set on it.
const keepFileInput = `const o=HTMLInputElement.prototype.click; HTMLInputElement.prototype.click=function(){if(this.type==='file'){this.id='walk-file'; this.style.cssText='position:fixed;top:0;left:0;z-index:9999'; document.body.appendChild(this); return} return o.call(this)}; 'ok'`

func (p page) fresh(ctx context.Context) error {
	if err := p.do(ctx, "set", "viewport", "1600", "1000"); err != nil {
		return err
	}
	if err := p.do(ctx, "reload"); err != nil {
		return err
	}
	if err := p.sleep(ctx, 20*time.Second); err != nil {
		return err
	}
	if _, err := p.eval(ctx, removeLoading); err != nil {
		return err
	}
	_, err := p.eval(ctx, keepFileInput)
	return err
}

func (p page) upload(ctx context.Context, files []string) error {
	if err := p.click(ctx, `button "Add media menu"`); err != nil {
		return err
	}
	if err := p.sleep(ctx, 2*time.Second); err != nil {
		return err
	}
	if err := p.click(ctx, `menuitem "Upload"`); err != nil {
		return err
	}
	if err := p.sleep(ctx, 2*time.Second); err != nil {
		return err
	}
	if err := p.do(ctx, append([]string{"upload", "#walk-file"}, files...)...); err != nil {
		return err
	}
	return p.sleep(ctx, 45*time.Second)
}

// attach puts an uploaded picture on the prompt, trying again while the page is
// still loading.
func (p page) attach(ctx context.Context, name string) error {
	for range 5 {
		ok, err := p.tryAttach(ctx, name)
		if ok || err != nil {
			return err
		}
		if err := p.sleep(ctx, 8*time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("could not put %s on the prompt", name)
}

func (p page) tryAttach(ctx context.Context, name string) (bool, error) {
	if _, err := p.eval(ctx, removeLoading); err != nil {
		return false, err
	}
	if _, err := p.eval(ctx, `[...document.querySelectorAll('[aria-label="Add ingredients to the prompt box"]')].pop()?.click()`); err != nil {
		return false, err
	}
	if err := p.sleep(ctx, 4*time.Second); err != nil {
		return false, err
	}
	search, err := p.ref(ctx, `textbox "Search assets"`)
	if search == "" || err != nil {
		return false, err
	}
	if err := p.do(ctx, "fill", search, name); err != nil {
		return false, err
	}
	if err := p.sleep(ctx, 4*time.Second); err != nil {
		return false, err
	}
	picked, err := p.eval(ctx, `(()=>{const o=[...document.querySelectorAll('[role=option]')].find(e=>e.textContent.includes(`+js(name)+`)); o&&o.click(); return o?'picked':'none'})()`)
	if err != nil {
		return false, err
	}
	if picked != "picked" {
		return false, p.do(ctx, "press", "Escape")
	}
	if err := p.sleep(ctx, 2*time.Second); err != nil {
		return false, err
	}
	// Some layouts add the picture as it is picked and show no button.
	add, err := p.ref(ctx, `button "Add to prompt"`)
	if err != nil {
		return false, err
	}
	if add != "" {
		if err := p.do(ctx, "click", add); err != nil {
			return false, err
		}
	}
	return true, p.sleep(ctx, 2*time.Second)
}

func (p page) submit(ctx context.Context, prompt string) error {
	box, err := p.ref(ctx, `textbox "What do you want`)
	if err != nil {
		return err
	}
	if box == "" {
		return fmt.Errorf("the Flow page has no prompt box; is the profile signed in?")
	}
	if err := p.do(ctx, "fill", box, prompt); err != nil {
		return err
	}
	return p.do(ctx, "press", "Enter")
}

// images lists the finished pictures whose prompt starts with tag.
func images(tag string) string {
	return `[...document.querySelectorAll('img')].filter(i=>i.alt.startsWith(` + js(tag) + `)&&i.naturalWidth>800)`
}

// fetch reads the src of an element out of the signed-in page.
func (p page) fetch(ctx context.Context, src string) ([]byte, error) {
	data, err := p.eval(ctx, `(async()=>{const u=`+src+`;if(!u)return '';const b=await (await fetch(u)).blob();return await new Promise(r=>{const f=new FileReader();f.onload=()=>r(f.result.split(',')[1]);f.readAsDataURL(b)})})()`)
	if err != nil {
		return nil, err
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("the page gave no file")
	}
	return b, nil
}

const videoCount = `document.querySelectorAll('[aria-label="Open video in editor"]').length`

const quoteCount = `(document.body.innerText.match(/costing \d+ credits/g)||[]).length`

// The quote that waits for an answer is the one next to the prompt box.
const openQuote = `(document.body.innerText.match(/costing \d+ credits\?[\s\S]{0,80}What do you want/g)||[]).slice(-1)[0]||''`

// Only "Approve" itself: "Always approve in project" would let later clips
// spend with no quote to check.
const approveQuote = `(()=>{const r=[...document.querySelectorAll('input[type=radio],[role=radio]')].filter(e=>/^Approve$/.test((e.getAttribute('aria-label')||e.closest('label,mat-radio-button')?.textContent||e.textContent).trim())&&!e.disabled).pop(); if(!r)return 'none'; r.click(); return 'clicked'})()`
