package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
)

//go:embed page.html
var pageHTML []byte

// dataMark is where the page's script finds its data.
var dataMark = []byte("/*DATA*/null")

// render puts the figures into the page. The JSON has no "<", which Go
// writes as an escape, so no text of the host can end the script.
func render(p *page) ([]byte, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return bytes.Replace(pageHTML, dataMark, b, 1), nil
}
