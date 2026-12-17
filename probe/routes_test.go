//go:build !harmony_release

package main

import "testing"

func TestSampleRoutes(t *testing.T) {
	got, err := sampleRoutes()
	if err != nil || got != "100.64.0.0/11,fd7a:115c:a1e0::/48" {
		t.Fatalf("routes = %q, err = %v", got, err)
	}
}
