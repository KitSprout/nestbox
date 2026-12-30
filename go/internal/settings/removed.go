package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// removedTime is the form of the time in the name of a removed folder's file.
const removedTime = "20060102T150405Z"

// FolderText is a folder's entry in folders.toml as it is written there, with
// the comments directly above it; nil when the file does not list the folder.
func FolderText(src []byte, short string) []byte {
	s := string(src)
	items, err := scan(s)
	if err != nil {
		return nil
	}
	b, ok := findBlock(s, items, short)
	if !ok {
		return nil
	}
	return []byte(s[b.start:b.end])
}

// SaveRemoved keeps the entry of a folder that leaves the list in
// config/removed/, in a file named after the folder and the time. An entry
// that was saved last already is not saved again.
func SaveRemoved(l layout.Layout, short string, entry []byte, now time.Time) error {
	body := append([]byte(fmt.Sprintf("# the entry of folder %s as it was when the folder was removed\n", short)), entry...)
	last, err := lastRemoved(l, short)
	if err != nil {
		return err
	}
	if last != "" {
		if b, err := os.ReadFile(last); err == nil && string(b) == string(body) {
			return nil
		}
	}
	if err := fsx.EnsureDir(l.Removed()); err != nil {
		return err
	}
	return fsx.WriteFile(filepath.Join(l.Removed(), short+"-"+now.UTC().Format(removedTime)+".toml"), body, layout.FileMode)
}

// lastRemoved is the newest file that keeps an entry of the folder; "" for none.
func lastRemoved(l layout.Layout, short string) (string, error) {
	ents, err := os.ReadDir(l.Removed())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	last := ""
	for _, e := range ents {
		at, ok := strings.CutPrefix(e.Name(), short+"-")
		at, toml := strings.CutSuffix(at, ".toml")
		if _, err := time.Parse(removedTime, at); ok && toml && err == nil && e.Name() > last {
			last = e.Name() // of one folder's names the later time sorts last
		}
	}
	if last == "" {
		return "", nil
	}
	return filepath.Join(l.Removed(), last), nil
}

// RemovedFolder is what a folder's entry held when the folder was last removed, as a set
// that lists this folder alone: a folder key's own value is read from it with For, a key
// the entry does not set has its default. Nil where nothing was kept, and an error where
// what was kept does not read.
func RemovedFolder(l layout.Layout, short string) (*Set, error) {
	path, err := lastRemoved(l, short)
	if path == "" {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	_, text, _ := strings.Cut(string(b), "\n") // the line above the entry
	if m := entryIn(text, short); m != nil {
		return &Set{folders: []folderEntry{{short, m}}}, nil
	}
	return nil, fmt.Errorf("%s does not hold the entry of %s", path, short)
}

// entryIn reads the entry of a folder out of what was kept of it. A version before
// kept the entry of a folder that others followed on the list turned round: it began
// where the entry differed from the next one, and what both begin with, such as
// [[folder]], stood at the end. So it is read from its [[folder]] on, and what stands
// before that after it. A line's end between the two was not always kept.
func entryIn(text, short string) map[string]any {
	at := 0
	for !strings.HasPrefix(strings.ReplaceAll(text[at:], " ", ""), "[[folder]]") {
		n := strings.IndexByte(text[at:], '\n')
		if n < 0 {
			return nil
		}
		at += n + 1
	}
	for _, between := range []string{"", "\n"} {
		doc, err := decodeDoc(text[at:] + between + text[:at])
		if err != nil {
			continue
		}
		if l, ok := folderList(doc); ok && len(l) == 1 && l[0]["short"] == short {
			return l[0]
		}
	}
	return nil
}
