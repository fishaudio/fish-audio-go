package fishaudio

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// gopls and staticcheck mark an identifier as deprecated only when its doc
// comment has a paragraph that starts with "Deprecated: ". Models that
// retire need one, not just prose.
func TestRetiringModelsHaveADeprecatedParagraph(t *testing.T) {
	want := map[string]string{"ModelS1": "shared.go", "ASRModelTranscribe1": "asr.go"}
	for name, file := range want {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		var doc string
		found := false
		ast.Inspect(f, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for _, id := range spec.Names {
				if id.Name == name {
					found = true
					doc = spec.Doc.Text()
				}
			}
			return true
		})
		if !found {
			t.Errorf("%s not found in %s", name, file)
			continue
		}
		if !strings.HasPrefix(doc, "Deprecated: ") && !strings.Contains(doc, "\n\nDeprecated: ") {
			t.Errorf("%s has no \"Deprecated: \" paragraph:\n%s", name, doc)
		}
	}
}
