package fetchcore

import "testing"

func TestSameSettings(t *testing.T) {
	for _, tc := range []struct {
		before, now string
		want        bool
	}{
		{before: `{"a":1,"b":[2]}`, now: "{\n  \"b\": [2],\n  \"a\": 1\n}\n", want: true},
		{before: `{"a":1}`, now: `{"a":2}`},
		{before: ``, now: `{"a":1}`},
		{before: `{"a":1}`, now: `{"a":`},
		{before: `{`, now: `{`, want: true},
	} {
		if got := sameSettings([]byte(tc.before), []byte(tc.now)); got != tc.want {
			t.Errorf("%q and %q: %t, want %t", tc.before, tc.now, got, tc.want)
		}
	}
}
