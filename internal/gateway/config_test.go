package gateway

import (
	"os"
	"strings"
	"testing"
)

func TestValidation(t *testing.T) {
	b, e := os.ReadFile("../../config/local.yaml")
	if e != nil {
		t.Fatal(e)
	}
	raw := string(b)
	for _, bad := range []string{raw + "unknown: true", raw + "---\n{}", raw + raw, strings.Replace(raw, "0.0.1:8080", "0.0.1:99999", 1), strings.Replace(raw, "weight: 1", "weight: 0", 1), strings.Replace(raw, "127.0.0.1:8101", "user@localhost:8101", 1), raw + "  - {id: duplicate, path: /api, match: prefix, pool: main, timeout: 1s}\n"} {
		if _, e := Load(strings.NewReader(bad)); e == nil {
			t.Fatal("invalid config accepted")
		}
	}
	c, e := Load(strings.NewReader(raw + "  - {id: special, path: /api/a, match: prefix, method: GET, pool: main, timeout: 1s}\n  - {id: exact, path: /api/a, match: exact, pool: main, timeout: 1s}\n  - {id: priority, path: /, match: prefix, priority: 2, method: POST, pool: main, timeout: 1s}\n"))
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range [][]string{{"GET", "/api/a", "exact"}, {"GET", "/api/a/b", "special"}, {"PUT", "/api/a/b", "api"}, {"POST", "/api/a", "priority"}} {
		r := c.match(tc[0], tc[1])
		if r == nil || r.ID != tc[2] {
			t.Fatal(tc, r)
		}
	}
}
func FuzzLoad(f *testing.F) {
	f.Add("routes: []")
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) < 8192 {
			Load(strings.NewReader(s))
		}
	})
}
