package rsi

import _ "embed"

// pageTemplate is the training chart. __SERIES_JSON__ and __REFRESH__ are replaced
// on every sample. encoding/json escapes angle brackets, so the embedded array
// cannot close the script tag.
//
//go:embed page.html
var pageTemplate string
