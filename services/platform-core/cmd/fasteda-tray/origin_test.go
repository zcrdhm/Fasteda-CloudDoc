package main

import "testing"

func TestOriginAllowedOnlyLoopbackOrLoggedInServer(t *testing.T) {
	ok := [][2]string{
		{"http://127.0.0.1:18088", "http://10.1.1.1:18088"},
		{"http://localhost:18088", ""},
		{"https://drive.example.com", "https://drive.example.com"},
	}
	for _, c := range ok {
		if !originAllowed(c[0], c[1]) {
			t.Fatalf("should allow %s against %s", c[0], c[1])
		}
	}
	bad := [][2]string{
		{"https://evil.example", "https://drive.example.com"},
		{"http://drive.example.com", "https://drive.example.com"},
		{"https://drive.example.com:8443", "https://drive.example.com"},
	}
	for _, c := range bad {
		if originAllowed(c[0], c[1]) {
			t.Fatalf("should reject %s against %s", c[0], c[1])
		}
	}
}
