package claudetext

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Trust is what Claude Code says of its trust in a folder.
type Trust struct {
	Trusted bool
	// Root is the folder under which the trust is recorded: the git
	// repository's root, or the folder itself.
	Root string
}

// ParseTrust reads what `claude workspace-trust --json --trust-only` prints.
func ParseTrust(out []byte) (Trust, error) {
	var a struct {
		Trusted   *bool  `json:"trusted"`
		Directory string `json:"directory"`
		Root      string `json:"root"`
	}
	if err := json.Unmarshal(out, &a); err != nil {
		return Trust{}, fmt.Errorf("workspace-trust: %w", err)
	}
	if a.Trusted == nil || a.Directory == "" {
		return Trust{}, errors.New("workspace-trust gave another form of answer")
	}
	t := Trust{Trusted: *a.Trusted, Root: a.Root}
	if t.Root == "" {
		t.Root = a.Directory
	}
	return t, nil
}
