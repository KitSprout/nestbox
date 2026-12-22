package cli

import "nestbox/internal/extension"

// steps adds, updates and prepares extensions again for this command.
func (r *run) steps() extension.Steps {
	return extension.Steps{Lay: r.env.Layout, Clock: r.env.Clock, Host: r.extensionHost(), Environ: r.env.Environ(), Out: r.env.Stderr}
}
