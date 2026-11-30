package a01spec

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

func TestRuntime_ASTStrictJSONv2AndZeroFloats(t *testing.T) {
	files := []string{"drill_a_core.go", "drill_b_ai_audit.go"}
	fset := token.NewFileSet()

	for _, fname := range files {
		file, err := parser.ParseFile(fset, fname, nil, 0)
		if err != nil {
			t.Fatalf("failed to parse %s: %v", fname, err)
		}

		hasJSONv2 := false
		for _, imp := range file.Imports {
			importPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("bad import literal in %s: %v", fname, err)
			}
			if importPath == "encoding/json" {
				t.Errorf("%s imports legacy \"encoding/json\"; must use Go 1.27 \"encoding/json/v2\"", fname)
			}
			if importPath == "encoding/json/v2" {
				hasJSONv2 = true
			}
		}
		if !hasJSONv2 {
			t.Errorf("%s must import \"encoding/json/v2\"", fname)
		}

		ast.Inspect(file, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			if id.Name == "float32" || id.Name == "float64" || id.Name == "ParseFloat" {
				pos := fset.Position(id.Pos())
				t.Errorf("%s:%d uses forbidden floating-point identifier %q in monetary code", fname, pos.Line, id.Name)
			}
			return true
		})
	}
}

func TestRuntime_StrictRejectDuplicateKeysAndInvalidUTF8(t *testing.T) {
	dupOrder := []byte(`{"order_id":"a","order_id":"b","tenant_id":"acme","lines":[{"sku":"X","quantity":1,"unit_price_cents":100,"currency":"USD"}]}`)
	if _, err := ParseOrderCommand(dupOrder); !errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("ParseOrderCommand duplicate keys err = %v, want ErrInvalidJSON", err)
	}

	invalidUTF8Order := []byte("{\"order_id\":\"ord-\xfe\",\"tenant_id\":\"acme\",\"lines\":[{\"sku\":\"X\",\"quantity\":1,\"unit_price_cents\":100,\"currency\":\"USD\"}]}")
	if _, err := ParseOrderCommand(invalidUTF8Order); !errors.Is(err, ErrInvalidJSON) {
		t.Fatalf("ParseOrderCommand invalid UTF-8 err = %v, want ErrInvalidJSON", err)
	}

	dupQuote := []byte(`{"quotes":[{"quote_id":"q1","quote_id":"q2","tenant_id":"acme","items":[{"sku":"X","quantity":1,"unit_price_decimal":"1.25","currency":"USD"}]}]}`)
	if _, err := ParseBatchQuotes(dupQuote); err == nil {
		t.Fatal("ParseBatchQuotes duplicate keys expected error, got nil")
	}

	invalidUTF8Quote := []byte("{\"quotes\":[{\"quote_id\":\"q1\",\"tenant_id\":\"ac\xffme\",\"items\":[{\"sku\":\"X\",\"quantity\":1,\"unit_price_decimal\":\"1.25\",\"currency\":\"USD\"}]}]}")
	if _, err := ParseBatchQuotes(invalidUTF8Quote); err == nil {
		t.Fatal("ParseBatchQuotes invalid UTF-8 expected error, got nil")
	}
}
