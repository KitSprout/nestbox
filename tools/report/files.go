package main

import (
	"io/fs"
	"slices"
	"syscall"
)

type fileID struct{ dev, ino uint64 }

func idOf(fi fs.FileInfo) (fileID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{uint64(st.Dev), uint64(st.Ino)}, true
}

func sortByTime(r []ownRecord) {
	slices.SortStableFunc(r, func(a, b ownRecord) int { return a.T.Compare(b.T) })
}
