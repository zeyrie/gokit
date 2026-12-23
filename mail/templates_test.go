package mail_test

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/zeyrie/crowzex/pkg/mail"
)

func files(contents map[string]string) fs.FS {
	fsys := fstest.MapFS{}
	for name, content := range contents {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return fsys
}

func TestTemplatesRender(t *testing.T) {
	templates, err := mail.ParseTemplates(files(map[string]string{
		"welcome.txt":  `Hi {{.Name}}`,
		"welcome.html": `{{template "header.html" .}}<p>Hi {{.Name}}</p>`,
		"header.html":  `<h1>Welcome</h1>`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	got, err := templates.Render("welcome", map[string]string{"Name": "<Ada>"})
	if err != nil {
		t.Fatal(err)
	}
	want := mail.Body{Text: "Hi <Ada>", HTML: "<h1>Welcome</h1><p>Hi &lt;Ada&gt;</p>"}
	if got != want {
		t.Errorf("Render = %+v, want %+v", got, want)
	}
}

func TestTemplatesRenderErrors(t *testing.T) {
	templates, err := mail.ParseTemplates(files(map[string]string{
		"welcome.txt": `Hi {{.Name}}`, "welcome.html": `<p>Hi {{.Name}}</p>`,
		"textonly.txt": `Hi`, "htmlonly.html": `<p>Hi</p>`,
	}))
	if err != nil {
		t.Fatal(err)
	}
	data := map[string]string{"Name": "Ada"}
	tests := []struct {
		name     string
		template string
		data     any
	}{
		{"unknown template", "missing", data},
		{"no HTML file", "textonly", data},
		{"no text file", "htmlonly", data},
		{"missing map key", "welcome", map[string]string{}},
		{"missing field", "welcome", struct{ Other string }{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if body, err := templates.Render(tt.template, tt.data); err == nil || body != (mail.Body{}) {
				t.Errorf("Render = %+v, %v; want only an error", body, err)
			}
		})
	}
}

func TestParseTemplatesErrors(t *testing.T) {
	tests := map[string]fs.FS{
		"nil file system": nil,
		"no files":        files(nil),
		"no HTML files":   files(map[string]string{"a.txt": "x"}),
		"syntax error":    files(map[string]string{"a.txt": "{{", "a.html": "x"}),
	}
	for name, fsys := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := mail.ParseTemplates(fsys); err == nil {
				t.Error("ParseTemplates succeeded, want an error")
			}
		})
	}
}
