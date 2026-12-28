package htmlbind

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"path"
	"strconv"
)

// dropUnusedImports removes every import the generated file never spells.
//
// Whether a package is needed is decided before emission, from what the
// template's values are typed as, and a value's type is not always written: an
// external returning url renders through .String() and names no url.URL, and a
// foreign record may carry a time.Time field nothing reads. Go refuses an
// unused import, so the decision is checked against the emitted code rather
// than trusted.
//
// Lines are cut from the formatted source rather than the file reprinted, so
// every comment — the //line directives included — keeps its bytes.
func dropUnusedImports(source []byte) ([]byte, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "generated.go", source, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse generated HTML code: %w\n%s", err, source)
	}
	used := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		if selector, ok := node.(*ast.SelectorExpr); ok {
			if ident, ok := selector.X.(*ast.Ident); ok {
				used[ident.Name] = true
			}
		}
		return true
	})
	type span struct{ start, end int }
	var cuts []span
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := path.Base(importPath)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "_" || name == "." || used[name] {
			continue
		}
		start := fset.Position(spec.Pos()).Offset
		end := fset.Position(spec.End()).Offset
		// The whole line goes: its indentation and its newline with it.
		for start > 0 && (source[start-1] == '\t' || source[start-1] == ' ') {
			start--
		}
		if end < len(source) && source[end] == '\n' {
			end++
		}
		cuts = append(cuts, span{start, end})
	}
	if len(cuts) == 0 {
		return source, nil
	}
	var out bytes.Buffer
	last := 0
	for _, cut := range cuts {
		out.Write(source[last:cut.start])
		last = cut.end
	}
	out.Write(source[last:])
	formatted, err := format.Source(out.Bytes())
	if err != nil {
		return nil, fmt.Errorf("format generated HTML code: %w\n%s", err, out.Bytes())
	}
	return formatted, nil
}
