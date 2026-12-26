package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed mount.mjs
var moduleTemplate string

//go:embed en.json
var englishMessages []byte

// Build a scoped module without evaluating scripts in the visitor's browser.
// The site owns the masthead, the main landmark, theme and footer.
func replayModule() ([]byte, error) {
	html, err := web.ReadFile("web/index.html")
	if err != nil {
		return nil, err
	}
	var markup, runtime strings.Builder
	for _, section := range [][2]string{
		{"<body>", "<header "},
		{`<main class="wrap">`, `<footer class="live-only">`},
		{"</main>", "</body>"},
	} {
		_, tail, found := strings.Cut(string(html), section[0])
		part, _, closed := strings.Cut(tail, section[1])
		if !found || !closed {
			return nil, fmt.Errorf("missing HTML boundary %s", section[0])
		}
		markup.WriteString(part)
	}
	for _, file := range []string{"web/app.js", "web/replay.js", "web/compare.js", "web/lab.js"} {
		data, err := web.ReadFile(file)
		if err != nil {
			return nil, err
		}
		runtime.Write(data)
		runtime.WriteString("\n")
	}
	encoded, err := json.Marshal(markup.String())
	if err != nil {
		return nil, err
	}
	module := strings.NewReplacer(`/* RPC_MARKUP */ ""`, string(encoded), "/* RPC_RUNTIME */", runtime.String()).Replace(moduleTemplate)
	return []byte(module), nil
}
