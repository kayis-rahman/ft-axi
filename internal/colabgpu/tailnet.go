package colabgpu

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Tailnet reads this machine's tailnet name and its owner's login from
// "tailscale status --json".
func Tailnet(status []byte) (name, login string, err error) {
	var s struct {
		BackendState string
		Self         struct {
			DNSName string
			UserID  int64
		}
		User map[string]struct{ LoginName string }
	}
	if err := json.Unmarshal(status, &s); err != nil {
		return "", "", fmt.Errorf("reading tailscale status: %w", err)
	}
	name = strings.TrimSuffix(s.Self.DNSName, ".")
	login = s.User[fmt.Sprint(s.Self.UserID)].LoginName
	if s.BackendState != "Running" || name == "" || login == "" {
		return "", "", errors.New("Tailscale is not running and signed in on this machine")
	}
	return name, login, nil
}
