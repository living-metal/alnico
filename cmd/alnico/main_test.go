package main

import (
	"bytes"
	"testing"
)

func TestRun(t *testing.T) {
	const usage = "Usage: alnico [help|version]\n"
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
		{"unknown command", []string{"sync", "--cursor=private"}, 2, "", usage},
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
