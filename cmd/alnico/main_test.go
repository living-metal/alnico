package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	const usage = "Usage: alnico [help|version|sync|export]\n"
	for _, tc := range []struct {
		name   string
		args   []string
		code   int
		stdout string
		stderr string
	}{
		{"no args", nil, 0, usage, ""},
		{"help", []string{"help"}, 0, usage, ""},
		{"version", []string{"--version"}, 0, "alnico dev (unknown)\n", ""},
		{"unknown command", []string{"invalid", "--cursor=private"}, 2, "", usage},
		{"unexpected argument", []string{"version", "private"}, 2, "", usage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			code := run(tc.args, &out, &errOut)
			if code != tc.code || out.String() != tc.stdout || errOut.String() != tc.stderr {
				t.Fatalf("got exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
			}
		})
	}
}

func TestPreviewRejectsMixedScopeBeforeConnecting(t *testing.T) {
	t.Setenv("ALNICO_SCOPE", `{"tenant_id":"tenant_demo","environment":"test","provider":"synthetic","account_id":"other"}`)
	var out, diag bytes.Buffer
	code := run([]string{"sync", "--provider-dir", "../../testdata/payout-17/provider", "--preview", "--request", "../../testdata/payout-17/request.json", "--plan-out", "unused"}, &out, &diag)
	if code == 0 || !bytes.Contains(diag.Bytes(), []byte("scope mismatch")) || out.Len() != 0 {
		t.Fatal(code, out.String(), diag.String())
	}
}

func TestRequireProvider(t *testing.T) {
	for _, mode := range []string{"--preview", "--apply=plan.json", "--resume=run-id"} {
		var out, diag bytes.Buffer
		if code := run([]string{"sync", mode}, &out, &diag); code != 2 || !strings.Contains(diag.String(), "--provider-dir required") || out.Len() != 0 {
			t.Fatal(code, diag.String())
		}
	}
}
