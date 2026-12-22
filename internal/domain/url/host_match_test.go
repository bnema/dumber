package url

import "testing"

func TestURIHostMatchesAny(t *testing.T) {
	tests := []struct {
		name  string
		uri   string
		hosts []string
		want  bool
	}{
		{name: "exact host", uri: "https://proton.me/mail", hosts: []string{"proton.me"}, want: true},
		{name: "subdomain", uri: "https://mail.proton.me/", hosts: []string{"proton.me"}, want: true},
		{name: "lookalike suffix", uri: "https://notproton.me/", hosts: []string{"proton.me"}, want: false},
		{name: "case and trailing dot", uri: "https://MAIL.PROTON.ME./", hosts: []string{"Proton.Me."}, want: true},
		{name: "one matching host", uri: "https://example.com/", hosts: []string{"other.test", "example.com"}, want: true},
		{name: "unparsable URI", uri: "https://exa mple.com/%zz", hosts: []string{"example.com"}, want: false},
		{name: "custom scheme without host", uri: "dumb://", hosts: []string{"new-tab"}, want: false},
		{name: "file URI without host", uri: "file:///tmp/page.html", hosts: []string{"tmp"}, want: false},
		{name: "about URI", uri: "about:blank", hosts: []string{"blank"}, want: false},
		{name: "IPv4 exact", uri: "https://192.0.2.1:8443/", hosts: []string{"192.0.2.1"}, want: true},
		{name: "IPv4 no subdomain", uri: "https://192.0.2.1/", hosts: []string{"0.2.1"}, want: false},
		{name: "IPv6 exact", uri: "https://[2001:db8::1]/", hosts: []string{"2001:db8::1"}, want: true},
		{name: "IPv6 no parent match", uri: "https://[2001:db8::1]/", hosts: []string{"db8::1"}, want: false},
		{name: "scoped IPv6 exact", uri: "https://[fe80::1%25eth0]/", hosts: []string{"fe80::1%eth0"}, want: true},
		{name: "scoped IPv6 no parent match", uri: "https://[fe80::1%25eth0]/", hosts: []string{"0::1%eth0"}, want: false},
		{name: "empty hosts", uri: "https://proton.me/", hosts: nil, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := URIHostMatchesAny(tt.uri, tt.hosts); got != tt.want {
				t.Fatalf("URIHostMatchesAny(%q, %q) = %t, want %t", tt.uri, tt.hosts, got, tt.want)
			}
		})
	}
}
