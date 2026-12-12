//go:build ignore

// go-decl prints one top-level function or method of a Go file, with
// its doc comment, exactly as the bytes stand in the file.
//
//	go run go-decl.go NAME FILE
//
// NAME comes first: go run reads every leading .go argument as a source
// file, so FILE first would be compiled, not passed on.
//
// NAME is a function, such as copyLoop, or Type.Method for a method,
// such as Tree.WriteAt. When FILE has no such declaration, go-decl
// prints nothing and exits 0. A read or parse error exits 1. (go run
// turns every other status into 1, so a third status cannot be seen.)
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "go-decl:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: go-decl NAME FILE")
	}
	src, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, args[1], src, parser.ParseComments)
	if err != nil {
		return err
	}
	fn := find(f, args[0])
	if fn == nil {
		return nil
	}
	start := fn.Pos()
	if fn.Doc != nil {
		start = fn.Doc.Pos()
	}
	_, err = fmt.Fprintf(out, "%s\n", src[fset.Position(start).Offset:fset.Position(fn.End()).Offset])
	return err
}

// find returns the first function or method named name, or nil.
func find(f *ast.File, name string) *ast.FuncDecl {
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if ok && declName(fn) == name {
			return fn
		}
	}
	return nil
}

// declName is "Name" for a function and "Type.Name" for a method.
func declName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	t := fn.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	switch x := t.(type) {
	case *ast.IndexExpr:
		t = x.X
	case *ast.IndexListExpr:
		t = x.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}
