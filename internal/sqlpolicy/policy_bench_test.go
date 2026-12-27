package sqlpolicy

import (
	"strings"
	"testing"
)

// typicalQuery is a 1 KB read-only statement of the kind a client sends to
// read data: several joins, a subquery and a WHERE clause with mixed
// conditions.
const typicalQuery = "SELECT o.id, o.amount, o.status, o.created_at, o.updated_at, c.name, c.email, c.region, " +
	"p.name AS product, p.sku AS product_sku, p.price AS product_price, " +
	"(SELECT COUNT(*) FROM order_items oi WHERE oi.order_id = o.id) AS item_count, " +
	"(SELECT SUM(oi.quantity * oi.unit_price) FROM order_items oi WHERE oi.order_id = o.id) AS order_total, " +
	"COALESCE(c.segment, 'default') AS customer_segment, UPPER(o.status) AS status_upper, " +
	"CONCAT(c.name, ' <', c.email, '>') AS customer_label, o.amount * 1.19 AS amount_with_tax " +
	"FROM orders o JOIN customers c ON c.id = o.customer_id " +
	"JOIN order_items oi ON oi.order_id = o.id JOIN products p ON p.id = oi.product_id " +
	"LEFT JOIN inventory i ON i.product_id = p.id AND i.warehouse = 'main' " +
	"WHERE o.created_at > '2026-01-01' AND o.status IN ('paid', 'shipped', 'completed') " +
	"AND c.region LIKE 'EU-%' AND p.price BETWEEN 10 AND 500 AND o.amount > 0 " +
	"AND c.active = 1 AND p.active = 1 AND o.deleted_at IS NULL " +
	"AND (i.stock > 0 OR i.stock IS NULL) " +
	"GROUP BY o.id, o.amount, o.status, o.created_at, o.updated_at, c.name, c.email, c.region, " +
	"p.name, p.sku, p.price, c.segment " +
	"HAVING COUNT(oi.id) > 0 AND SUM(oi.quantity * oi.unit_price) < 10000 " +
	"ORDER BY o.created_at DESC, o.amount DESC LIMIT 50 OFFSET 0"

func BenchmarkDecideTypicalQuery(b *testing.B) {
	if size := len(typicalQuery); size < 900 || size > 1300 {
		b.Fatalf("typicalQuery is %d bytes, want about 1 KB", size)
	}
	p := Policy{Database: "appdb"}
	d := p.Decide(Query, typicalQuery)
	if d.Reject != nil || d.Risk != RiskReadOnly {
		b.Fatalf("typicalQuery was not accepted as read-only: %+v", d)
	}
	b.SetBytes(int64(len(typicalQuery)))
	b.ReportAllocs()
	for b.Loop() {
		p.Decide(Query, typicalQuery)
	}
}

func BenchmarkDecideSimpleQuery(b *testing.B) {
	sql := "SELECT id, name FROM users WHERE id = 1"
	p := Policy{Database: "appdb"}
	b.ReportAllocs()
	for b.Loop() {
		p.Decide(Query, sql)
	}
}

func BenchmarkDecideInList(b *testing.B) {
	// About 45 KB: the largest statement a client is likely to send in one call.
	sql := "SELECT id FROM t WHERE id IN (1" + strings.Repeat(",1", 11000) + ")"
	p := Policy{Database: "appdb"}
	b.SetBytes(int64(len(sql)))
	b.ReportAllocs()
	for b.Loop() {
		p.Decide(Query, sql)
	}
}
