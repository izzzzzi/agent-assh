package redact

import (
	"strings"
	"testing"
)

// Compare the optimized path with applying every rule in order, even across newlines.
func FuzzRedactionEquivalence(f *testing.F) {
	for _, s := range []string{
		"", "обычный текст", "\xfftoken=example\xfe", fakeAWSKey, "ASIA" + fakeAWSKey[4:], fakeJWT,
		"bEaReR\r\n" + fakeOpaque, "https://app:sample@host", "password\n=\n'example'",
		"CONFIG.DATABASE_PASSWD=x", "PWD=x", "x\u017fecret=x", "pa\u017f\u017fword=x",
		"api_\u212aey=x", "APP.to\u212aen=x", "SeCrEt=x", "secret-access-key-base=x",
		"access_key=x", "client-secret=x", "privatekey=x", "db.api_key: 'one' PWD=two",
		"token=" + fakeAWSKey, "token=Bearer " + fakeOpaque, "password=https://app:sample@host",
		"ghp_" + strings.Repeat("a", 36), "github_pat_" + fakeOpaque, "xoxb-" + fakeOpaque,
		"sk-" + fakeOpaque, "AIza" + strings.Repeat("a", 35),
		"-----BEGIN RSA " + "PRIVATE KEY-----\nbody\n-----END RSA PRIVATE KEY-----\npassword=x",
		"-----BEGIN " + "PRIVATE KEY-----\nbody",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		want, count := redactPEMBlocks(s)
		for _, p := range patterns {
			count += len(p.re.FindAllStringIndex(want, -1))
			want = p.re.ReplaceAllString(want, p.repl)
		}
		got, res := String(s)
		if got != want || res.Count != count {
			t.Fatalf("got %q (%d), want %q (%d)", got, res.Count, want, count)
		}
	})
}

func BenchmarkRedactLog(b *testing.B) {
	line := "2026-07-14 08:31:25 INFO GET /v1/heartbeat HTTP/1.1 200 3ms    \n"
	secret := "app.DB_PASSWORD=fake_value"
	secret += strings.Repeat(" ", len(line)-len(secret)-1) + "\n"
	for _, tc := range []struct {
		name, log string
		count     int
	}{
		{"plain", strings.Repeat(line, 4096), 0},
		{"sparse", strings.Repeat(line, 2048) + secret + strings.Repeat(line, 2047), 1},
		{"dense", strings.Repeat(secret, 4096), 4096},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.SetBytes(int64(len(tc.log)))
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if _, res := String(tc.log); res.Count != tc.count {
					b.Fatalf("got %d matches, want %d", res.Count, tc.count)
				}
			}
		})
	}
}
