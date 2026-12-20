package gryphline

import "testing"

func TestNormalizeAccountToken(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain base64 with plus and slash",
			in:   "  abc+def/ghi==  ",
			want: "abc+def/ghi==",
		},
		{
			name: "percent encoded cookie value",
			in:   "abc%2Bdef%2Fghi%3D%3D",
			want: "abc+def/ghi==",
		},
		{
			name: "invalid percent escape stays trimmed",
			in:   "abc%ZZdef",
			want: "abc%ZZdef",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeAccountToken(tc.in); got != tc.want {
				t.Fatalf("NormalizeAccountToken(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSignV2Deterministic(t *testing.T) {
	sign, headerJSON := SignV2("/api/v1/game/player/binding", "", "1700000000", "test-salt")
	wantHeader := `{"platform":"3","timestamp":"1700000000","dId":"","vName":"1.0.0"}`
	if headerJSON != wantHeader {
		t.Fatalf("headerJSON = %s, want %s", headerJSON, wantHeader)
	}
	if len(sign) != 32 {
		t.Fatalf("expected 32-char md5 hex sign, got %q (len=%d)", sign, len(sign))
	}
	sign2, _ := SignV2("/api/v1/game/player/binding", "", "1700000000", "test-salt")
	if sign != sign2 {
		t.Fatalf("SignV2 not deterministic: %q != %q", sign, sign2)
	}
}

func TestSignV1Lengths(t *testing.T) {
	if got := SignV1Cred("1700000000", "cred-val"); len(got) != 32 {
		t.Fatalf("SignV1Cred len = %d, want 32", len(got))
	}
	if got := SignV1Salt("/web/v1/game/endfield/attendance", "", "1700000000", "salt-val"); len(got) != 32 {
		t.Fatalf("SignV1Salt len = %d, want 32", len(got))
	}
}
