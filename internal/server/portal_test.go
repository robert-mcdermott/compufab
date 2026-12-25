package server

import (
	"io/fs"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"
)

func TestPortalFiles(t *testing.T) {
	p := portal()
	get := func(method, path string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	first := get("GET", "/")
	if first.Code != 200 || !strings.HasPrefix(first.Header().Get("Content-Type"), "text/html") || !strings.Contains(first.Header().Get("Content-Security-Policy"), "default-src 'none'") {
		t.Fatalf("%d %v", first.Code, first.Header())
	}
	if w := get("GET", "/app.js", "If-None-Match", first.Header().Get("ETag")); w.Code != 304 {
		t.Fatal("sends unchanged files again:", w.Code)
	}
	for _, x := range [][2]string{{"GET", "/nope"}, {"GET", "/portal/"}, {"GET", "/../server.go"}, {"POST", "/"}, {"GET", "/index.html/"}} {
		if w := get(x[0], x[1]); w.Code != 404 && w.Code != 301 {
			t.Errorf("%v: %d", x, w.Code)
		}
	}

	// Every file that a page names must exist, come from here, and be allowed
	// by the policy above.
	named := regexp.MustCompile(`(?:src|href)="([^"#]+)"|from '([^']+)'`)
	unsafe := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function|\son\w+="|\sstyle="|https?://(?:[^w]|w[^w])`)
	fs.WalkDir(portalFiles, "portal", func(name string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			return err
		}
		b, _ := fs.ReadFile(portalFiles, name)
		if bad := unsafe.Find(b); bad != nil {
			t.Errorf("%s uses %q", name, bad)
		}
		for _, m := range named.FindAllStringSubmatch(string(b), -1) {
			if w := get("GET", path.Join("/", m[1]+m[2])); w.Code != 200 || path.Ext(m[1]+m[2]) == ".js" && !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
				t.Errorf("%s names %s: %d %s", name, m[1]+m[2], w.Code, w.Header().Get("Content-Type"))
			}
		}
		return nil
	})
}
