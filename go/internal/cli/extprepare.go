package cli

import (
	"os"

	"nestbox/internal/extension"
)

// steps adds, updates and prepares extensions again for this command.
func (r *run) steps() extension.Steps {
	environ := r.env.Environ
	if environ == nil {
		environ = os.Environ
	}
	return extension.Steps{Lay: r.env.Layout, Clock: r.env.Clock, Host: r.extensionHost(), Environ: environ(), Out: r.env.Stderr}
}
