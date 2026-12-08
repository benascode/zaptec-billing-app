package mail

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
)

func TestBuildHeaders(t *testing.T) {
	s := SMTP{From: "billing@Example.com", FromName: "Example Owners"}
	msg, err := s.build(Message{
		To:          []string{"anna@example.com"},
		Subject:     "Rechnung Ladestation November 2026",
		Body:        "Guten Tag Anna <Muster>\n\nIm Anhang.\n\nFreundliche Grüsse\nVerwaltung",
		Attachments: []Attachment{{Name: "r.pdf", Data: []byte("%PDF-1.7")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := msg.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"@example.com>\r\n", // Message-ID in the sender's domain
	} {
		if !strings.Contains(out, want) {
			t.Errorf("message lacks %q", want)
		}
	}
	// Structure: mixed{ alternative{ text/plain, text/html }, application/pdf }.
	parsed, err := mail.ReadMessage(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if got := partTypes(t, parsed.Header.Get("Content-Type"), parsed.Body); got != "multipart/mixed[multipart/alternative[text/plain text/html] application/pdf]" {
		t.Errorf("MIME structure %s", got)
	}
	for _, bad := range []string{"User-Agent:", "X-Mailer:", "go-mail"} {
		if strings.Contains(out, bad) {
			t.Errorf("message contains %q", bad)
		}
	}
	if id := msg.GetMessageID(); !strings.HasSuffix(id, "@example.com>") || len(id) < 40 {
		t.Errorf("Message-ID %q", id)
	}
}

// partTypes describes the MIME tree of a part as "type[child child]".
func partTypes(t *testing.T, contentType string, body io.Reader) string {
	t.Helper()
	media, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(media, "multipart/") {
		return media
	}
	r := multipart.NewReader(body, params["boundary"])
	var children []string
	for {
		p, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		children = append(children, partTypes(t, p.Header.Get("Content-Type"), p))
	}
	return media + "[" + strings.Join(children, " ") + "]"
}

func TestBuildFromWithName(t *testing.T) {
	// MAIL_FROM may carry a display name when MAIL_FROM_NAME is empty.
	msg, err := SMTP{From: "Billing <billing@example.com>"}.build(Message{To: []string{"a@example.com"}, Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if id := msg.GetMessageID(); !strings.HasSuffix(id, "@example.com>") {
		t.Errorf("Message-ID %q", id)
	}
}

func TestToHTML(t *testing.T) {
	got := toHTML("Guten Tag Anna <Muster>\n\nZeile 1\nZeile 2\n")
	for _, want := range []string{"<p>Guten Tag Anna &lt;Muster&gt;</p>", "<p>Zeile 1<br>Zeile 2</p>"} {
		if !strings.Contains(got, want) {
			t.Errorf("toHTML = %s, want %s", got, want)
		}
	}
}

func TestDomainOf(t *testing.T) {
	for in, want := range map[string]string{"Zaptec@FS167.ch": "fs167.ch", `"a@b"@example.com`: "example.com"} {
		if got := domainOf(in); got != want {
			t.Errorf("domainOf(%s) = %q", in, got)
		}
	}
}
