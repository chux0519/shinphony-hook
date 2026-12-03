package main

// H1 lint: every refusal or early return on the event path records a reason.
// This lists the returns that do not, by reading the Go source of the path:
// the route capture (captureContextWhy, captureHcSnapshotWhy), decide, the
// sender built by deliver, and the /v1/agent-events handler.
import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

func lintFuncs(t *testing.T, files ...string) (map[string]*ast.FuncDecl, *token.FileSet) {
	t.Helper()
	fset := token.NewFileSet()
	out := map[string]*ast.FuncDecl{}
	for _, f := range files {
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				out[fn.Name.Name] = fn
			}
		}
	}
	return out, fset
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

func keyed(c *ast.CompositeLit, key string) ast.Expr {
	for _, el := range c.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			if id, ok := kv.Key.(*ast.Ident); ok && id.Name == key {
				return kv.Value
			}
		}
	}
	return nil
}

// returnsWithoutReason lists the returns in body that check rejects.
func returnsWithoutReason(fset *token.FileSet, body ast.Node, check func(*ast.ReturnStmt) bool, skipFuncLits bool) []string {
	var out []string
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok && skipFuncLits {
			return false
		}
		if r, ok := n.(*ast.ReturnStmt); ok && !check(r) {
			out = append(out, fset.Position(r.Pos()).String())
		}
		return true
	})
	return out
}

func TestTraceEveryEarlyReturnHasAReason(t *testing.T) {
	funcs, fset := lintFuncs(t, "context.go", "hc_context.go", "rex_context.go", "agent_events.go", "delivery.go", "agent_events_handler.go")
	var missing []string
	// Route capture: the reason is the last result, a route.* code or traceOK.
	for _, name := range []string{"captureContextWhy", "captureHcSnapshotWhy", "boundedHcContextWhy", "captureRexWhy"} {
		fn := funcs[name]
		if fn == nil {
			t.Fatalf("%s is gone: update the lint", name)
		}
		missing = append(missing, returnsWithoutReason(fset, fn.Body, func(r *ast.ReturnStmt) bool {
			if len(r.Results) == 1 {
				call, ok := r.Results[0].(*ast.CallExpr)
				if !ok {
					return false
				}
				id, ok := call.Fun.(*ast.Ident)
				return ok && strings.HasSuffix(id.Name, "Why")
			}
			if len(r.Results) != 2 {
				return false
			}
			if id, ok := r.Results[1].(*ast.Ident); ok && id.Name == "traceOK" {
				return true
			}
			code, ok := stringLit(r.Results[1])
			if ok && !knownTraceReason("hook", "route", code) {
				t.Errorf("%s: %s is not in the route list of trace-v1.md", fset.Position(r.Pos()), code)
			}
			return ok && code != ""
		}, true)...)
	}
	// decide: every return is a decision with a known Reason, or a Status.
	missing = append(missing, returnsWithoutReason(fset, funcs["decide"].Body, func(r *ast.ReturnStmt) bool {
		if len(r.Results) != 1 {
			return false
		}
		c, ok := r.Results[0].(*ast.CompositeLit)
		if !ok {
			return false
		}
		if keyed(c, "Status") != nil {
			return true
		}
		code, ok := stringLit(keyed(c, "Reason"))
		if ok && !knownTraceReason("hook", "decision", "decision."+code) {
			t.Errorf("%s: decision.%s is not in the decision list of trace-v1.md", fset.Position(r.Pos()), code)
		}
		return ok && code != ""
	}, true)...)
	// The sender: every return is a result with a Code, or the v1 retry.
	var sender *ast.FuncLit
	ast.Inspect(funcs["deliver"].Body, func(n ast.Node) bool {
		if f, ok := n.(*ast.FuncLit); ok && sender == nil {
			sender = f
		}
		return true
	})
	if sender == nil {
		t.Fatal("deliver has no sender closure: update the lint")
	}
	missing = append(missing, returnsWithoutReason(fset, sender.Body, func(r *ast.ReturnStmt) bool {
		if len(r.Results) != 1 {
			return false
		}
		switch x := r.Results[0].(type) {
		case *ast.CallExpr:
			id, ok := x.Fun.(*ast.Ident)
			return ok && id.Name == "send"
		case *ast.CompositeLit:
			code := keyed(x, "Code")
			if s, ok := stringLit(code); ok {
				return s != ""
			}
			return code != nil
		}
		return false
	}, false)...)
	// The handler: a return comes right after the trace record that says why.
	handler := funcs["ServeHTTP"]
	ast.Inspect(handler.Body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		block, ok := n.(*ast.BlockStmt)
		if !ok {
			return true
		}
		for i, st := range block.List {
			if _, ok := st.(*ast.ReturnStmt); !ok {
				continue
			}
			traced := false
			for j := i - 1; j >= 0 && !traced; j-- {
				if es, ok := block.List[j].(*ast.ExprStmt); ok {
					if call, ok := es.X.(*ast.CallExpr); ok {
						if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "add" && fmt.Sprint(sel.X) == "tr" {
							traced = true
						}
					}
				}
			}
			if !traced {
				missing = append(missing, fset.Position(st.Pos()).String())
			}
		}
		return true
	})
	for _, m := range missing {
		t.Errorf("early return without a trace reason: %s", m)
	}
}
