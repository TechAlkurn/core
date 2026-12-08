package activerecord

import "testing"

func TestQuoteColumn(t *testing.T) {
	ok := map[string]string{
		"amount":            "`amount`",
		" amount ":          "`amount`",
		"orders.amount":     "`orders`.`amount`",
		"`orders`.`amount`": "`orders`.`amount`",
		"`total_2`":         "`total_2`",
	}
	for in, want := range ok {
		got, err := quoteColumn(in)
		if err != nil || got != want {
			t.Errorf("quoteColumn(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "price*qty", "a.b.c", "amount) FROM x; --", "`a`b`", "amount`", "."} {
		if got, err := quoteColumn(in); err == nil {
			t.Errorf("quoteColumn(%q) = %q; want error", in, got)
		}
	}
}
