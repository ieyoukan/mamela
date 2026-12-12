package linux

import "github.com/ieyoukan/mamela/internal/caps"

// A file's sha256 is of what the declaration says the file holds, which a person reads in the
// declaration itself: the capabilities say the file's path (what writing it can do), not its
// digest, which changes with every edit of the content (ADR 0021).
func init() {
	caps.Register(caps.Extension{Name: Name, Content: []string{KeyFileSHA256}})
}
