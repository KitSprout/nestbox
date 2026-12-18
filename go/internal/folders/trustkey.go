package folders

import "nestbox/internal/fsx"

// The trust key and the real path of a folder are worked out by fsx, which
// install uses as well.

func realPath(p string) (string, error) { return fsx.RealPath(p) }

func trustKey(folder string) (string, error) { return fsx.TrustKey(folder) }
