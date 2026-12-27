package colabgpu

import "testing"

// Intent: the page is for the owner of this machine's tailnet node only. The
// shape is "tailscale status --json" 1.104, names replaced.
func TestTailnetNamesThisMachineAndItsOwner(t *testing.T) {
	status := `{"BackendState":"Running",
		"Self":{"DNSName":"mac.example-tailnet.ts.net.","UserID":5566369487758245},
		"User":{"1":{"LoginName":"guest@example.com"},"5566369487758245":{"LoginName":"owner@example.com"}}}`
	name, login, err := Tailnet([]byte(status))
	if err != nil || name != "mac.example-tailnet.ts.net" || login != "owner@example.com" {
		t.Errorf("got %q %q %v", name, login, err)
	}
	if _, _, err := Tailnet([]byte(`{"BackendState":"Stopped","Self":{"DNSName":"a.ts.net.","UserID":1},"User":{"1":{"LoginName":"x"}}}`)); err == nil {
		t.Error("a stopped Tailscale must be refused")
	}
}
