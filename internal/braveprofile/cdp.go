package braveprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/coder/websocket"
)

// cdp is the little of the DevTools protocol the tab keeper needs. The HTTP
// endpoints cannot open a background tab or say which tab opened a popup.
type cdp struct {
	conn *websocket.Conn
	next int
}

const cdpTimeout = 10 * time.Second

func dialCDP(ctx context.Context, port int) (*cdp, error) {
	ctx, cancel := context.WithTimeout(ctx, cdpTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL(port)+"/json/version", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return nil, err
	}
	conn, _, err := websocket.Dial(ctx, v.WS, nil)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(64 << 20)
	return &cdp{conn: conn}, nil
}

func (c *cdp) close() { c.conn.CloseNow() }

func (c *cdp) call(ctx context.Context, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, cdpTimeout)
	defer cancel()
	c.next++
	b, err := json.Marshal(map[string]any{"id": c.next, "method": method, "params": params})
	if err != nil {
		return err
	}
	if err := c.conn.Write(ctx, websocket.MessageText, b); err != nil {
		return err
	}
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("%s: %w", method, err)
		}
		var msg struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			return err
		}
		if msg.ID != c.next {
			continue
		}
		if msg.Error != nil {
			return errors.New(method + ": " + msg.Error.Message)
		}
		if result == nil {
			return nil
		}
		return json.Unmarshal(msg.Result, result)
	}
}

type target struct {
	ID     string `json:"targetId"`
	Type   string `json:"type"`
	URL    string `json:"url"`
	Opener string `json:"openerId"`
	// OpenerFrame is the opening tab's main frame, which shares its id. Brave
	// keeps it after that tab closes, when openerId is dropped; openerId covers
	// a popup opened from a frame inside the tab.
	OpenerFrame string `json:"openerFrameId"`
}

// pages lists the browser's tabs and popup windows.
func (c *cdp) pages(ctx context.Context) ([]target, error) {
	var r struct {
		Targets []target `json:"targetInfos"`
	}
	if err := c.call(ctx, "Target.getTargets", map[string]any{}, &r); err != nil {
		return nil, err
	}
	p := r.Targets[:0]
	for _, t := range r.Targets {
		if t.Type == "page" {
			p = append(p, t)
		}
	}
	return p, nil
}

func (c *cdp) open(ctx context.Context, url string) (string, error) {
	var r struct {
		ID string `json:"targetId"`
	}
	err := c.call(ctx, "Target.createTarget", map[string]any{"url": url, "background": true}, &r)
	return r.ID, err
}
