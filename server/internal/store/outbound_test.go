package store

import "testing"

// TestJmapSessionURL: a JMAP session is at the RFC's well-known path on the incoming
// host unless the person set an override, and the port only appears where it is not
// HTTPS's own. The reference builds the same URL in
// src/Infrastructure/JmapClient/JmapClient.php :: sessionUrl, and an account that
// points at the wrong document syncs nothing at all.
func TestJmapSessionURL(t *testing.T) {
	port := func(n int32) *int32 { return &n }

	cases := []struct {
		name     string
		host     string
		port     *int32
		override string
		want     string
	}{
		{name: "the well-known path", host: "mail.example.test", want: "https://mail.example.test/.well-known/jmap"},
		{name: "a host with its own port", host: "mail.example.test", port: port(8443),
			want: "https://mail.example.test:8443/.well-known/jmap"},
		{name: "HTTPS's own port is left out", host: "mail.example.test", port: port(443),
			want: "https://mail.example.test/.well-known/jmap"},
		{name: "no port at all", host: "mail.example.test", port: port(0),
			want: "https://mail.example.test/.well-known/jmap"},
		{name: "a host pasted with its scheme", host: "https://mail.example.test", want: "https://mail.example.test/.well-known/jmap"},
		{name: "a host with a path", host: "mail.example.test/jmap/", want: "https://mail.example.test/.well-known/jmap"},
		{name: "an override wins", host: "ignored.example.test", override: " https://jmap.example.test/api/session ",
			want: "https://jmap.example.test/api/session"},
		{name: "no host and no override", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := jmapSessionURL(tc.host, tc.port, tc.override); got != tc.want {
				t.Fatalf("jmapSessionURL(%q, %v, %q) = %q, want %q", tc.host, tc.port, tc.override, got, tc.want)
			}
		})
	}
}
