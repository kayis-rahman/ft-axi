package colabgpu

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// A runtime name is Prefix, an optional owner, the accelerator and the start
// time. Parsing from the right keeps it unambiguous when the owner itself
// contains hyphens or looks like an accelerator.
var (
	reRuntime  = regexp.MustCompile(`^` + Prefix + `(?:(.+)-)?(?:t4|l4|a100)-\d+$`)
	reNotAlnum = regexp.MustCompile(`[^a-z0-9]+`)
)

// OwnerSlug turns a caller's owner id, normally a task key such as DEMO-159,
// into the lower-case form used in runtime names.
func OwnerSlug(owner string) (string, error) {
	slug := strings.Trim(reNotAlnum.ReplaceAllString(strings.ToLower(owner), "-"), "-")
	if slug == "" {
		return "", errors.New("no owner: pass --owner or set FM_COLAB_OWNER to this task's key, so this job never touches another task's runtime")
	}
	return slug, nil
}

// runtimeName names a new runtime for owner (already a slug).
func runtimeName(owner, gpu string, unix int64) string {
	return fmt.Sprintf("%s%s-%s-%d", Prefix, owner, strings.ToLower(gpu), unix)
}

// ownerOf returns the owner slug in a runtime name; "" for a name this version
// did not write (older runtimes had no owner).
func ownerOf(name string) string {
	if m := reRuntime.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}
