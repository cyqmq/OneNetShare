package proxy

import "testing"

func TestLooksLikeHTTPStart(t *testing.T) {
	cases := []struct {
		b    byte
		want bool
	}{
		{'G', true}, {'P', true}, {'C', true}, {'D', true},
		{0x16, false}, // TLS ClientHello
		{0x00, false}, {0x05, false}, {'g', false}, {'s', false},
	}
	for _, c := range cases {
		if got := looksLikeHTTPStart(c.b); got != c.want {
			t.Errorf("looksLikeHTTPStart(%#x) = %v, want %v", c.b, got, c.want)
		}
	}
}
