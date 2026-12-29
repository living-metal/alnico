package contract

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestRequest(t *testing.T) {
	b, err := os.ReadFile("../../testdata/payout-17/request.json")
	if err != nil {
		t.Fatal(err)
	}
	q, err := ParseRequest(b)
	if err != nil {
		t.Fatal(err)
	}
	beforeStart := Instant{Time: q.Start.Add(-time.Nanosecond)}
	beforeEnd := Instant{Time: q.End.Add(-time.Nanosecond)}
	if q.Contains(beforeStart) || !q.Contains(q.Start) || !q.Contains(beforeEnd) || q.Contains(q.End) {
		t.Fatal("expected [start,end)")
	}
	for _, tc := range [][2]string{{"tenant_demo", " "},
		{"04T", "01T"},
		{"03-04", "02-28"},
		{"00Z", "00"},
		{"00Z", "00.0000000001Z"},
		{"00Z", "00+24:00"},
		{"refund", "fee"}} {
		if _, err := ParseRequest([]byte(strings.Replace(string(b), tc[0], tc[1], 1))); err == nil {
			t.Error(tc)
		}
	}
	if _, err := ParseRequest([]byte(strings.Replace(string(b), "00Z", "00+01:00", 1))); err != nil {
		t.Fatal(err)
	}
}
