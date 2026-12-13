// go_pos prints "line:col" for a Go symbol in a file.
// Usage: go run go_pos.go SYMBOL FILE.go
// SYMBOL forms: Func, Type, Type.Method, Type.Field, Func:var, Type.Method:var
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go_pos SYMBOL FILE.go")
		os.Exit(2)
	}
	sym, file := os.Args[1], os.Args[2]
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	pos := findSymbol(f, sym)
	if !pos.IsValid() {
		os.Exit(0)
	}
	p := fset.Position(pos)
	fmt.Printf("%d:%d\n", p.Line, p.Column)
}

func findSymbol(f *ast.File, sym string) token.Pos {
	scope, varName, hasVar := strings.Cut(sym, ":")
	recv, member, hasDot := strings.Cut(scope, ".")

	if hasVar {
		fn := findFunc(f, recv, member, hasDot)
		if fn == nil {
			return token.NoPos
		}
		return findInFunc(fn, varName)
	}
	if hasDot {
		if fn := findFunc(f, recv, member, true); fn != nil {
			return fn.Name.Pos()
		}
		return findField(f, recv, member)
	}
	if fn := findFunc(f, recv, "", false); fn != nil {
		return fn.Name.Pos()
	}
	return findTopValueOrType(f, recv)
}

func recvTypeName(expr ast.Expr) string {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if idx, ok := expr.(*ast.IndexExpr); ok {
		expr = idx.X
	}
	if id, ok := expr.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}

func findFunc(f *ast.File, recv, name string, isMethod bool) *ast.FuncDecl {
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		if isMethod {
			if fn.Recv == nil || len(fn.Recv.List) == 0 {
				continue
			}
			if recvTypeName(fn.Recv.List[0].Type) == recv && fn.Name.Name == name {
				return fn
			}
		} else if fn.Recv == nil && fn.Name.Name == recv {
			return fn
		}
	}
	return nil
}

func findFieldName(list *ast.FieldList, name string) token.Pos {
	if list == nil {
		return token.NoPos
	}
	for _, field := range list.List {
		for _, id := range field.Names {
			if id.Name == name {
				return id.Pos()
			}
		}
	}
	return token.NoPos
}

func findInFunc(fn *ast.FuncDecl, name string) token.Pos {
	if pos := findFieldName(fn.Type.Params, name); pos.IsValid() {
		return pos
	}
	if pos := findFieldName(fn.Type.Results, name); pos.IsValid() {
		return pos
	}
	if fn.Body == nil {
		return token.NoPos
	}
	var hits []token.Pos
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		hits = appendLocalDecl(hits, n, name)
		return true
	})
	if len(hits) != 1 {
		return token.NoPos
	}
	return hits[0]
}

func appendLocalDecl(hits []token.Pos, n ast.Node, name string) []token.Pos {
	switch s := n.(type) {
	case *ast.AssignStmt:
		if s.Tok == token.DEFINE {
			return appendIdentExprs(hits, s.Lhs, name)
		}
	case *ast.RangeStmt:
		if s.Tok == token.DEFINE {
			return appendIdentExprs(hits, []ast.Expr{s.Key, s.Value}, name)
		}
	case *ast.ValueSpec:
		for _, id := range s.Names {
			if id.Name == name {
				hits = append(hits, id.Pos())
			}
		}
	}
	return hits
}

func appendIdentExprs(hits []token.Pos, exprs []ast.Expr, name string) []token.Pos {
	for _, e := range exprs {
		if id, ok := e.(*ast.Ident); ok && id.Name == name {
			hits = append(hits, id.Pos())
		}
	}
	return hits
}

func findStructType(f *ast.File, typeName string) *ast.StructType {
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.TYPE {
			continue
		}
		for _, s := range gd.Specs {
			ts, ok := s.(*ast.TypeSpec)
			if ok && ts.Name.Name == typeName {
				st, _ := ts.Type.(*ast.StructType)
				return st
			}
		}
	}
	return nil
}

func findField(f *ast.File, typeName, fieldName string) token.Pos {
	st := findStructType(f, typeName)
	if st == nil {
		return token.NoPos
	}
	return findFieldName(st.Fields, fieldName)
}

func findTopValueOrType(f *ast.File, name string) token.Pos {
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, s := range gd.Specs {
			switch sp := s.(type) {
			case *ast.TypeSpec:
				if sp.Name.Name == name {
					return sp.Name.Pos()
				}
			case *ast.ValueSpec:
				for _, id := range sp.Names {
					if id.Name == name {
						return id.Pos()
					}
				}
			}
		}
	}
	return token.NoPos
}
