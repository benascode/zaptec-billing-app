// Package mail sends the invoices and the report by SMTP (STARTTLS on
// port 587, implicit TLS on port 465; the server certificate is always
// verified) or, in dry-run mode, writes them to a directory instead.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"html"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	gomail "github.com/wneessen/go-mail"
)

// Attachment is a file attached to a message.
type Attachment struct {
	Name string
	Data []byte
}

// Message is one e-mail.
type Message struct {
	To          []string
	Cc          []string
	Subject     string
	Body        string
	Attachments []Attachment
}

// Sender delivers messages.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// SMTP sends through an SMTP server with authentication.
type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	FromName string
}

// Send delivers m.
func (s SMTP) Send(ctx context.Context, m Message) error {
	msg, err := s.build(m)
	if err != nil {
		return err
	}
	opts := []gomail.Option{
		gomail.WithPort(s.Port),
		gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover),
		gomail.WithUsername(s.Username),
		gomail.WithPassword(s.Password),
		gomail.WithTimeout(60 * time.Second),
	}
	if s.Port == 465 {
		opts = append(opts, gomail.WithSSL())
	} else {
		opts = append(opts, gomail.WithTLSPolicy(gomail.TLSMandatory))
	}
	client, err := gomail.NewClient(s.Host, opts...)
	if err != nil {
		return fmt.Errorf("smtp client: %w", err)
	}
	if err := client.DialAndSendWithContext(ctx, msg); err != nil {
		// An error after the server accepted the message (RSET/QUIT) is not
		// a failed delivery; retrying would send it twice.
		if msg.IsDelivered() {
			slog.Warn("smtp: message delivered, error while closing the connection", "error", err)
			return nil
		}
		return fmt.Errorf("smtp send: %w", err)
	}
	return nil
}

// build turns m into a MIME message: plain text plus an HTML alternative,
// a Message-ID in the sender's domain and no mailer headers.
func (s SMTP) build(m Message) (*gomail.Msg, error) {
	msg := gomail.NewMsg(gomail.WithNoDefaultUserAgent())
	var err error
	if s.FromName != "" {
		err = msg.FromFormat(s.FromName, s.From)
	} else {
		err = msg.From(s.From)
	}
	if err != nil {
		return nil, fmt.Errorf("mail from: %w", err)
	}
	if err := msg.To(m.To...); err != nil {
		return nil, fmt.Errorf("mail to: %w", err)
	}
	if len(m.Cc) > 0 {
		if err := msg.Cc(m.Cc...); err != nil {
			return nil, fmt.Errorf("mail cc: %w", err)
		}
	}
	msg.Subject(m.Subject)
	msg.SetDate()
	from := msg.GetFrom()
	if len(from) == 0 {
		return nil, fmt.Errorf("mail from: no address")
	}
	msg.SetMessageIDWithValue(rand.Text() + "@" + domainOf(from[0].Address))
	msg.SetBodyString(gomail.TypeTextPlain, m.Body)
	msg.AddAlternativeString(gomail.TypeTextHTML, toHTML(m.Body))
	for _, a := range m.Attachments {
		if err := msg.AttachReader(a.Name, bytes.NewReader(a.Data)); err != nil {
			return nil, fmt.Errorf("mail attachment %s: %w", a.Name, err)
		}
	}
	return msg, nil
}

// domainOf returns the domain of a bare e-mail address (the part after
// the last "@", as a quoted local part may contain one).
func domainOf(addr string) string {
	return strings.ToLower(addr[strings.LastIndex(addr, "@")+1:])
}

// toHTML renders a plain-text body as simple HTML: blank lines separate
// paragraphs, single line breaks stay.
func toHTML(body string) string {
	var sb strings.Builder
	sb.WriteString(`<!DOCTYPE html><html><body style="font-family:Arial,Helvetica,sans-serif;font-size:14px;line-height:1.5">`)
	for _, p := range strings.Split(strings.TrimSpace(body), "\n\n") {
		lines := strings.Split(strings.TrimSpace(p), "\n")
		for i, l := range lines {
			lines[i] = html.EscapeString(l)
		}
		sb.WriteString("<p>" + strings.Join(lines, "<br>") + "</p>")
	}
	sb.WriteString("</body></html>")
	return sb.String()
}

// Directory writes each message's attachments plus a text file with the
// recipients, subject and body into Dir instead of sending it.
type Directory struct {
	Dir string
}

// Send writes m to the directory.
func (d Directory) Send(_ context.Context, m Message) error {
	if err := os.MkdirAll(d.Dir, 0o750); err != nil {
		return err
	}
	var names []string
	for _, a := range m.Attachments {
		name := filepath.Base(a.Name)
		if err := os.WriteFile(filepath.Join(d.Dir, name), a.Data, 0o600); err != nil {
			return err
		}
		names = append(names, name)
	}
	txt := fmt.Sprintf("To: %s\nCc: %s\nSubject: %s\nAttachments: %s\n\n%s",
		strings.Join(m.To, ", "), strings.Join(m.Cc, ", "), m.Subject, strings.Join(names, ", "), m.Body)
	base := "message"
	if len(names) > 0 {
		base = strings.TrimSuffix(names[0], filepath.Ext(names[0]))
	}
	if err := os.WriteFile(filepath.Join(d.Dir, base+".txt"), []byte(txt), 0o600); err != nil {
		return err
	}
	slog.Info("dry run: message written instead of sent", "dir", d.Dir, "subject", m.Subject, "attachments", names)
	return nil
}
