package orchestration

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// timeUnits are the duration constants of package time.
var timeUnits = map[string]bool{
	"Nanosecond": true, "Microsecond": true, "Millisecond": true,
	"Second": true, "Minute": true, "Hour": true,
}

// durationReaders are the time.Duration methods that read a duration as a
// number of units.
var durationReaders = map[string]bool{
	"Nanoseconds": true, "Microseconds": true, "Milliseconds": true,
	"Seconds": true, "Minutes": true, "Hours": true,
}

// TestACostTestHoldsNoAbsoluteTime keeps every cost test of this package free of
// a time no host can promise: an engine cost is held by a ratio of readings of
// one run, or by a machine-independent count on a fixed workload against a
// committed ceiling. A comparison with a duration constant, or of a duration
// read as a number against a literal, is refused. A sleep is no comparison.
func TestACostTestHoldsNoAbsoluteTime(t *testing.T) {
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			cmp, ok := node.(*ast.BinaryExpr)
			if !ok || !isOrdering(cmp.Op) {
				return true
			}
			if namesATimeUnit(cmp.X) || namesATimeUnit(cmp.Y) ||
				readsADurationAgainstALiteral(cmp.X, cmp.Y) || readsADurationAgainstALiteral(cmp.Y, cmp.X) {
				t.Errorf("%s: %s compares a cost with an absolute time; compare a ratio of one run's readings, or a count against its ceiling",
					fset.Position(cmp.Pos()), src[fset.Position(cmp.Pos()).Offset:fset.Position(cmp.End()).Offset])
			}
			return true
		})
	}
}

func isOrdering(op token.Token) bool {
	return op == token.LSS || op == token.GTR || op == token.LEQ || op == token.GEQ
}

// namesATimeUnit reports whether expr mentions a duration constant of package
// time, such as 2*time.Second.
func namesATimeUnit(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(node ast.Node) bool {
		if sel, ok := node.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "time" && timeUnits[sel.Sel.Name] {
				found = true
			}
		}
		return !found
	})
	return found
}

// readsADurationAgainstALiteral reports whether reader reads a duration as a
// number of units, such as wall.Seconds(), and other is a number literal.
func readsADurationAgainstALiteral(reader, other ast.Expr) bool {
	call, ok := reader.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !durationReaders[sel.Sel.Name] {
		return false
	}
	lit, ok := other.(*ast.BasicLit)
	return ok && (lit.Kind == token.INT || lit.Kind == token.FLOAT) && !strings.HasPrefix(lit.Value, "0x")
}
