package egress

import "testing"

// TestOperatorNoProxy pins which destinations skip the operator's proxy.
func TestOperatorNoProxy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		noProxy, host, port string
		want                bool
	}{
		{noProxy: "*", host: "a.test", port: "443", want: true},
		{noProxy: "a.test", host: "a.test", port: "443", want: true},
		{noProxy: "x.test, A.TEST", host: "a.test", port: "443", want: true},
		{noProxy: ".corp.test", host: "api.corp.test", port: "443", want: true},
		{noProxy: "*.corp.test", host: "api.corp.test", port: "443", want: true},
		{noProxy: "corp.test", host: "notcorp.test", port: "443"},
		{noProxy: "a.test:8443", host: "a.test", port: "443"},
		{noProxy: "a.test:443", host: "a.test", port: "443", want: true},
		{noProxy: "10.0.0.0/8", host: "10.1.2.3", port: "443", want: true},
		{noProxy: "10.0.0.0/8", host: "a.test", port: "443"},
		{noProxy: "", host: "a.test", port: "443"},
	} {
		up, err := operatorProxy([]string{"HTTPS_PROXY=http://proxy.test:3128", "NO_PROXY=" + tc.noProxy})
		if err != nil {
			t.Fatal(err)
		}
		if got := up.bypasses(tc.host, tc.port); got != tc.want {
			t.Errorf("NO_PROXY=%q, %s:%s bypasses = %v, want %v", tc.noProxy, tc.host, tc.port, got, tc.want)
		}
	}
}
