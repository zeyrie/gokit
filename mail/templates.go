package mail

import (
	"fmt"
	htmltemplate "html/template"
	"io/fs"
	"strings"
	texttemplate "text/template"
)

// Body is the rendered content of a message.
type Body struct {
	Text string
	HTML string
}

// Templates renders message bodies from pairs of template files. It is safe for concurrent use.
type Templates struct {
	text *texttemplate.Template
	html *htmltemplate.Template
}

// ParseTemplates parses the *.txt files in the root of fsys with text/template and the *.html files with
// html/template, which escapes data for HTML. Use fs.Sub when they live in a subdirectory of an embed.FS.
//
// All files with the same extension are parsed together, so they can share a layout: any file can use another
// one, or a block it defines, with {{template "name" .}}. Block names must therefore be unique per extension.
func ParseTemplates(fsys fs.FS) (*Templates, error) {
	if fsys == nil {
		return nil, fmt.Errorf("mail: templates: %w file system: must not be nil", ErrInvalid)
	}
	// A missing map key is an error, because the alternative is mailing "<no value>" to someone.
	const strict = "missingkey=error"
	text, err := texttemplate.New("").Option(strict).ParseFS(fsys, "*.txt")
	if err != nil {
		return nil, fmt.Errorf("mail: parse text templates: %w", err)
	}
	html, err := htmltemplate.New("").Option(strict).ParseFS(fsys, "*.html")
	if err != nil {
		return nil, fmt.Errorf("mail: parse HTML templates: %w", err)
	}
	return &Templates{text: text, html: html}, nil
}

// Render executes the pair name.txt and name.html with data. Both files must exist.
func (t *Templates) Render(name string, data any) (Body, error) {
	var text, html strings.Builder
	if err := t.text.ExecuteTemplate(&text, name+".txt", data); err != nil {
		return Body{}, fmt.Errorf("mail: render text: %w", err)
	}
	if err := t.html.ExecuteTemplate(&html, name+".html", data); err != nil {
		return Body{}, fmt.Errorf("mail: render HTML: %w", err)
	}
	return Body{Text: text.String(), HTML: html.String()}, nil
}
