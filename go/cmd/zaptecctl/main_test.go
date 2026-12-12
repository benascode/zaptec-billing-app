package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestArguments(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{nil, "missing command"},
		{[]string{"bill"}, "unknown command"},
		{[]string{"collect", "--dry-run"}, "does not apply"},
		{[]string{"run", "--period", "2026-11"}, "only applies to invoice"},
		{[]string{"invoice", "--year", "2026"}, "only applies to report"},
		{[]string{"invoice", "extra"}, "unexpected argument"},
		{[]string{"invoice", "--nope"}, "not defined"},
		{[]string{"payments"}, "want import or open"},
		{[]string{"payments", "pay"}, "want import or open"},
		{[]string{"payments", "import"}, "no file given"},
		{[]string{"payments", "import", "-", "a.xml"}, "only alone"},
		{[]string{"payments", "open", "x"}, "unexpected argument"},
	}
	for _, tc := range tests {
		var out bytes.Buffer
		err := run(context.Background(), tc.args, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: err = %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestVersionAndHelp(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"version"}, nil, &out); err != nil || strings.TrimSpace(out.String()) != "dev" {
		t.Errorf("version: %q %v", out.String(), err)
	}
	out.Reset()
	if err := run(context.Background(), []string{"help"}, nil, &out); err != nil || !strings.Contains(out.String(), "zaptecctl run") {
		t.Errorf("help: %v", err)
	}
}
