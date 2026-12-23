// gen writes ../../../../opdval_tags.txt: what encoding/json does with the fields of Kubernetes' and
// the operators' own API types, where it is not what the field's Go name says.
//
//	go run ./testdata/opdebug/val/gen module=dir[,package dir…] … > opdval_tags.txt
//
// module is the import path the directory stands for. Lines: "#import/path", then a type and its
// exceptions: Field=name (another name), Field~ (inline), Field! (printed when empty too), Field- (never),
// Field? (an empty struct is left out too).
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

func main() {
	for _, arg := range os.Args[1:] {
		mod, rest, _ := strings.Cut(arg, "=")
		dirs := strings.Split(rest, ",")
		for _, sub := range dirs[1:] {
			pkg(path.Join(mod, sub), filepath.Join(dirs[0], sub))
		}
	}
}

func pkg(imp, dir string) {
	fs := token.NewFileSet()
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	var lines []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || strings.HasPrefix(filepath.Base(f), "zz_") || strings.HasSuffix(f, ".pb.go") {
			continue
		}
		af, err := parser.ParseFile(fs, f, nil, parser.SkipObjectResolution)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok {
				return true
			}
			if st, ok := ts.Type.(*ast.StructType); ok {
				if l := fields(st); l != "-" {
					lines = append(lines, strings.TrimSpace(ts.Name.Name+" "+l))
				}
			}
			return false
		})
	}
	if len(lines) == 0 {
		fmt.Fprintln(os.Stderr, "nothing in", dir)
		os.Exit(1)
	}
	sort.Strings(lines)
	fmt.Println("#" + imp)
	for _, l := range lines {
		fmt.Println(l)
	}
}

func fields(st *ast.StructType) string {
	var out []string
	tagged := false
	for _, f := range st.Fields.List {
		tag := ""
		if f.Tag != nil {
			tag = reflect.StructTag(strings.Trim(f.Tag.Value, "`")).Get("json")
		}
		tagged = tagged || tag != ""
		names := []string{}
		for _, n := range f.Names {
			names = append(names, n.Name)
		}
		embedded := len(names) == 0
		if embedded {
			t := f.Type
			if s, ok := t.(*ast.StarExpr); ok {
				t = s.X
			}
			switch t := t.(type) {
			case *ast.SelectorExpr:
				names = []string{t.Sel.Name}
			case *ast.Ident:
				names = []string{t.Name}
			}
		}
		name, opts, _ := strings.Cut(tag, ",")
		for _, n := range names {
			if !ast.IsExported(n) {
				continue
			}
			switch {
			case tag == "-":
				out = append(out, n+"-")
				continue
			case embedded && name == "":
				out = append(out, n+"~")
				continue
			}
			s := n
			as := name
			if as == "" {
				as = n
			}
			if as != strings.ToLower(n[:1])+n[1:] {
				s += "=" + as
			}
			if !strings.Contains(opts, "omitempty") && !strings.Contains(opts, "omitzero") {
				s += "!"
			}
			if strings.Contains(opts, "omitzero") {
				s += "?"
			}
			if s != n {
				out = append(out, s)
			}
		}
	}
	if !tagged {
		return "-"
	}
	return strings.Join(out, " ")
}
