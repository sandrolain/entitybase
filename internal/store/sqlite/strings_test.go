package sqlite

import "testing"

func TestPrefixEnd(t *testing.T) {
	for _, tc := range []struct {
		prefix, end string
		bounded     bool
	}{
		{"ab", "ac", true},
		{"perch\u00e9", "perch\u00ea", true},
		{"a\ud7ff", "a\ue000", true},
		{"a\U0010ffff", "b", true},
		{"\U0010ffff", "", false},
	} {
		end, bounded := prefixEnd(tc.prefix)
		if end != tc.end || bounded != tc.bounded {
			t.Errorf("%q: got %q %v", tc.prefix, end, bounded)
		}
	}
}
