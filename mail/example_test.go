package mail_test

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"testing/fstest"

	"github.com/zeyrie/crowzex/pkg/mail"
)

// Render a message from templates and send it. The log driver stands in for a real provider.
func Example() {
	// In a program, this is usually an embed.FS.
	templates, err := mail.ParseTemplates(fstest.MapFS{
		"welcome.txt":  {Data: []byte("Welcome, {{.Name}}!")},
		"welcome.html": {Data: []byte("<p>Welcome, {{.Name}}!</p>")},
	})
	if err != nil {
		fmt.Println(err)
		return
	}
	body, err := templates.Render("welcome", map[string]string{"Name": "Ada"})
	if err != nil {
		fmt.Println(err)
		return
	}

	withoutTime := func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey {
			return slog.Attr{}
		}
		return a
	}
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{ReplaceAttr: withoutTime}))
	mailer, err := mail.NewLog(mail.LogOptions{Logger: logger})
	if err != nil {
		fmt.Println(err)
		return
	}

	err = mailer.Send(context.Background(), mail.Message{
		To: "ada@example.com", Subject: "Welcome", Text: body.Text, HTML: body.HTML,
	})
	if err != nil {
		fmt.Println("failed; worth retrying:", !mail.IsPermanent(err))
	}
	// Output: level=INFO msg="email logged, not sent" to=ada@example.com subject=Welcome text="Welcome, Ada!"
}
