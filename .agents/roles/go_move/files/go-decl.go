//go:build ignore

// go-decl prints or deletes one top-level function or method of a Go file,
// with its doc comment, using the Go AST.
//
//	go run go-decl.go NAME FILE
//	go run go-decl.go --delete --apply|--check NAME FILE
//
// NAME comes first in print mode: go run reads every leading .go argument as
// a source file, so FILE first would be compiled, not passed on.
//
// NAME is a function, such as copyLoop, or Type.Method for a method,
// such as Tree.WriteAt. In print mode, when FILE has no such declaration,
// go-decl prints nothing and exits 0. In --delete mode, a missing declaration
// exits 1. A read or parse error exits 1.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "go-decl:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 4 && args[0] == "--delete" && (args[1] == "--apply" || args[1] == "--check") {
		return deleteDecl(args[2], args[3], args[1] == "--apply", out)
	}
	if len(args) != 2 {
		return fmt.Errorf("usage: go-decl [--delete --apply|--check] NAME FILE")
	}
	src, start, end, found, err := locate(args[0], args[1])
	if err != nil || !found {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", src[start:end])
	return err
}

func locate(name, path string) (src []byte, start, end int, found bool, err error) {
	src, err = os.ReadFile(path)
	if err != nil {
		return nil, 0, 0, false, err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		return nil, 0, 0, false, err
	}
	fn := find(f, name)
	if fn == nil {
		return src, 0, 0, false, nil
	}
	pos := fn.Pos()
	if fn.Doc != nil {
		pos = fn.Doc.Pos()
	}
	return src, fset.Position(pos).Offset, fset.Position(fn.End()).Offset, true, nil
}

func deleteDecl(name, path string, apply bool, out io.Writer) error {
	src, start, end, found, err := locate(name, path)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%s not found in %s", name, path)
	}
	updated := cutRange(src, start, end)
	if _, err := parser.ParseFile(token.NewFileSet(), path, updated, parser.ParseComments); err != nil {
		return fmt.Errorf("result does not parse: %w", err)
	}
	if apply {
		if err := writeAtomic(path, updated); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(out, "changed")
	return err
}

func cutRange(src []byte, start, end int) []byte {
	if start > 0 && src[start-1] == '\n' {
		hasBlankBefore := start >= 2 && src[start-2] == '\n'
		if end < len(src) && src[end] == '\n' {
			if hasBlankBefore {
				start--
			}
			end++
		} else {
			start--
		}
	} else if end < len(src) && src[end] == '\n' {
		end++
	}
	out := make([]byte, 0, len(src)-(end-start))
	out = append(out, src[:start]...)
	out = append(out, src[end:]...)
	return out
}

func writeAtomic(path string, data []byte) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	info, err := os.Stat(real)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(real), ".go-decl-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(info.Mode().Perm()); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, real); err != nil {
		return err
	}
	ok = true
	return nil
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

func unwrapParen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// declName is "Name" for a function and "Type.Name" for a method.
func declName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	t := unwrapParen(fn.Recv.List[0].Type)
	if s, ok := t.(*ast.StarExpr); ok {
		t = unwrapParen(s.X)
	}
	switch x := t.(type) {
	case *ast.IndexExpr:
		t = unwrapParen(x.X)
	case *ast.IndexListExpr:
		t = unwrapParen(x.X)
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}
