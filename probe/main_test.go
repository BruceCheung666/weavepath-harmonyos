package main

import "testing"

func TestInlineFileID(t *testing.T) {
	if inlineFileID([]byte("来自鸿蒙\n第二行 😀")) != "091916c2cb89352e3846e085fe57abec" ||
		inlineFileID([]byte("https://example.test/path")) != "8a0d074c3884429b3e3c7938f754816d" {
		t.Fatal("Android inline file name mismatch")
	}
	if inlineFileID(nil) != "" || inlineFileID(make([]byte, 65537)) != "" || len(inlineFileID(make([]byte, 65536))) != 32 {
		t.Fatal("inline message bounds")
	}
}

func TestRouteIndex(t *testing.T) {
	for input, want := range map[string]int{
		`{"Address":"::ffff:192.0.2.27","Routes":["192.0.2.0/24","192.0.2.0/26"]}`: 2,
		`{"Address":"2001:db8:0:0:0:0:0:1","Routes":["2001:db8::/64"]}`:            1,
		`{"Address":"198.51.100.1","Routes":["192.0.2.0/24"]}`:                     0,
		`{"Address":"198.51.100.1","Routes":["0.0.0.0/0"]}`:                        -1,
		`{"Address":"invalid"}`: -1,
		`[]`:                    -1,
	} {
		if got := routeIndex(input); got != want {
			t.Errorf("%s: got %d, want %d", input, got, want)
		}
	}
}
