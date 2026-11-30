package engine

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The engine knows only the general building blocks: no pack, track, module, skill or lab
// ID from the content packs may appear in its code or its page.
func TestEngineNamesNoContent(t *testing.T) {
	packs, _ := filepath.Glob("../../packs/*/pack.yaml")
	if len(packs) == 0 {
		t.Skip("no packs beside the app")
	}
	var ids []string
	// Module codes (L1, W10) are left out: they are too short to tell from ordinary text.
	idLine := regexp.MustCompile(`(?m)^\s*-?\s*id:\s*([A-Za-z0-9-]+)\s*$`)
	for _, p := range packs {
		dir := filepath.Dir(p)
		ids = append(ids, filepath.Base(dir))
		b, _ := os.ReadFile(p)
		for _, m := range idLine.FindAllStringSubmatch(string(b), -1) {
			ids = append(ids, m[1])
		}
		for _, sub := range []string{"skills", "labs"} {
			files, _ := filepath.Glob(filepath.Join(dir, sub, "*.yaml"))
			for _, f := range files {
				ids = append(ids, strings.TrimSuffix(filepath.Base(f), ".yaml"))
			}
		}
	}
	code, _ := filepath.Glob("*.go")
	code = append(code, "../../main.go", "../../web/static/app.js", "../../web/static/index.html")
	for _, f := range code {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if len(id) < 3 {
				continue
			}
			if regexp.MustCompile(`(^|[^A-Za-z0-9-])` + regexp.QuoteMeta(id) + `([^A-Za-z0-9-]|$)`).Match(b) {
				t.Errorf("%s names %q, which comes from a content pack", f, id)
			}
		}
	}
}
