package colabgpu

import "testing"

// DEMO-159: a runtime's owner is read back from its name, from the right, so an
// owner that is a prefix of another, or that ends like an accelerator, never
// matches the wrong runtime.
func TestOwnerOfRuntimeName(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"fmgpu-demo-159-l4-1700000000", "demo-159"},
		{"fmgpu-demo-l4-1700000000", "demo"},
		{"fmgpu-x-l4-a100-1700000000", "x-l4"},
		{"fmgpu-l4-1700000000", ""}, // started before owners existed
		{"fmgpu-1700000000", ""},    // oldest form
		{"my-notebook", ""},         // not this tool's
	} {
		if got := ownerOf(c.name); got != c.want {
			t.Errorf("ownerOf(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestOwnerSlug(t *testing.T) {
	for in, want := range map[string]string{"DEMO-159": "demo-159", " app_89 ": "app-89", "ABC-729": "abc-729"} {
		if got, err := OwnerSlug(in); err != nil || got != want {
			t.Errorf("OwnerSlug(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := OwnerSlug(" -- "); err == nil {
		t.Error("an owner with no letters or digits must be refused")
	}
}

// A runtime named for an owner round-trips through the name written for it.
func TestRuntimeNameRoundTrips(t *testing.T) {
	if got := ownerOf(runtimeName("demo-159", "L4", 1700000000)); got != "demo-159" {
		t.Fatalf("got %q", got)
	}
}
