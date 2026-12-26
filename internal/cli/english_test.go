package cli

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// germanText matches umlauts, German quotes and common German words. "die"
// and "alt" are missing on purpose: they are English words too.
var germanText = regexp.MustCompile(`(?i)[äöüß„“]|\b(nicht|keine?|und|oder|ist|wird|vom|der|das|für|mit|ohne|bis|weitere|` +
	`hinweis|anmeldung|einladung(en)?|bindung|zertifikate?|verlauf|wechsel|abgelaufene?|entfernt|beigetreten|` +
	`gesperrt|fehlt|fehler(haft)?|offen|unbekannt|gelb|rot|warnung|bild(er)?)\b`)

// Behaviour: no hard-coded German in the string literals of the binaries
// (translated texts live in internal/i18n/messages).
func TestNoGermanStringLiterals(t *testing.T) {
	for _, dir := range []string{"../../cmd", "../../internal"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
				return err
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				// Unquoted, otherwise the n of an escaped newline hides the word after it.
				text, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Errorf("%s: %v", fset.Position(lit.Pos()), err)
				} else if germanText.MatchString(text) {
					t.Errorf("%s: German text %s", fset.Position(lit.Pos()), lit.Value)
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
