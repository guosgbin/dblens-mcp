package tools

import (
	"strings"
	"testing"
)

func TestValidIdentifier(t *testing.T) {
	for _, ok := range []string{"orders", "订单表", "order-table", "MyTable", "_t", "a1$b", strings.Repeat("名", 64)} {
		if !ValidIdentifier(ok) {
			t.Fatalf("want valid: %q", ok)
		}
	}
	for _, bad := range []string{"", "a`b", `a"b`, "a\\b", "a b", "ent.t", strings.Repeat("名", 65), "t;drop"} {
		if ValidIdentifier(bad) {
			t.Fatalf("want invalid: %q", bad)
		}
	}
}
